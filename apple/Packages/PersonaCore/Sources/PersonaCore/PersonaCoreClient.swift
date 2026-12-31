import Foundation
import PersonaCoreC
import Synchronization
@_exported import PersonaCoreWire

/// Host callbacks arrive on the Rust worker thread, not the main actor. They must return promptly and must not free
/// or synchronously flush the client that is invoking them. Network and other blocking work belongs to the host.
public struct PersonaCoreCallbacks: Sendable {
    public var changed: @Sendable (UInt64) -> Void
    public var changedChat: (@Sendable (String, UInt64) -> Void)?
    public var run: @Sendable (Effect) throws -> Void

    public init(changed: @escaping @Sendable (UInt64) -> Void = { _ in },
                changedChat: (@Sendable (String, UInt64) -> Void)? = nil,
                run: @escaping @Sendable (Effect) throws -> Void) {
        self.changed = changed
        self.changedChat = changedChat
        self.run = run
    }
}

public enum PersonaCoreError: Error, Equatable {
    case creationFailed
    case closed
    case dispatchFailed
    case flushTimedOut
    case invalidPatch
    case callbackFailed(String)
}

private final class CallbackBox: @unchecked Sendable {
    let callbacks: PersonaCoreCallbacks
    let failures = Mutex<[String]>([])
    init(_ callbacks: PersonaCoreCallbacks) { self.callbacks = callbacks }
}

/// An owned C core handle. Value codecs are Sendable. The native lease registry accepts calls racing close and never
/// joins the worker on an ordinary call's last lease. Close clears the ID and owns worker shutdown outside the lock.
/// `flush` remains test-only and must not run synchronously in a host callback; `close` also belongs outside it.
private struct NativeHandle: @unchecked Sendable {
    let raw: OpaquePointer
}

public final class PersonaCoreClient: @unchecked Sendable {
    private let lock = NSLock()
    private var handle: OpaquePointer?
    private let callbackBox: CallbackBox

    public convenience init(config: Config, callbacks: PersonaCoreCallbacks) throws {
        try self.init(bytes: config.bincodeSerialize(), callbacks: callbacks)
    }

    public convenience init(config: CoreConfig, callbacks: PersonaCoreCallbacks) throws {
        try self.init(bytes: config.bincodeSerialize(), callbacks: callbacks)
    }

    private init(bytes: [UInt8], callbacks: PersonaCoreCallbacks) throws {
        let box = CallbackBox(callbacks)
        callbackBox = box
        let context = Unmanaged.passRetained(box).toOpaque()
        var host = PersonaCoreHost(context: context, changed: { context, version in
            guard let context else { return }
            Unmanaged<CallbackBox>.fromOpaque(context).takeUnretainedValue().callbacks.changed(version)
        }, run: { context, bytes, length in
            guard let context else { return }
            let box = Unmanaged<CallbackBox>.fromOpaque(context).takeUnretainedValue()
            let data = bytes.map { Data(bytes: $0, count: length) } ?? Data()
            guard let effect = try? Effect.bincodeDeserialize(input: [UInt8](data)) else {
                box.failures.withLock { $0.append("invalid effect bytes") }
                return
            }
            do { try box.callbacks.run(effect) } catch {
                box.failures.withLock { $0.append(String(describing: error)) }
            }
        }, release: { context in
            guard let context else { return }
            _ = Unmanaged<CallbackBox>.fromOpaque(context).takeRetainedValue()
        })
        handle = bytes.withUnsafeBufferPointer { buffer in
            persona_core_new(host, buffer.baseAddress, buffer.count)
        }
        guard handle != nil else {
            // `persona_core_new` consumes the host even when config decoding or worker creation fails.
            host.context = nil
            throw PersonaCoreError.creationFailed
        }
        let registered = persona_core_set_changed_chat(handle, { context, chat, length, version in
            guard let context else { return }
            let box = Unmanaged<CallbackBox>.fromOpaque(context).takeUnretainedValue()
            guard let callback = box.callbacks.changedChat else {
                box.callbacks.changed(version)
                return
            }
            let data = chat.map { Data(bytes: $0, count: length) } ?? Data()
            if let chat = String(data: data, encoding: .utf8) {
                callback(chat, version)
            }
        })
        guard registered else {
            close()
            throw PersonaCoreError.creationFailed
        }
    }

    deinit {
        close()
    }

    public func dispatch(_ action: Action) throws {
        let bytes = try action.bincodeSerialize()
        try withHandle { handle in
            try bytes.withUnsafeBufferPointer { buffer in
                guard persona_core_dispatch(handle, buffer.baseAddress, buffer.count) else {
                    throw PersonaCoreError.dispatchFailed
                }
            }
        }
    }

    /// Start one sync group, then step it in order. This waits for the worker; use a serial background
    /// executor, never the main actor or a callback. Closing the client discards the driver.
    public func sync(_ command: SyncCommand) throws -> SyncReply {
        let input = try command.bincodeSerialize()
        // Don't hold the client lock while waiting: an earlier worker callback can use this client.
        let handle = try withHandle { $0 }
        let bytes = input.withUnsafeBufferPointer { persona_core_sync(handle, $0.baseAddress, $0.count) }
        defer { persona_core_bytes_free(bytes) }
        guard let data = bytes.data else { throw PersonaCoreError.dispatchFailed }
        return try SyncReply.bincodeDeserialize(input: Array(UnsafeBufferPointer(start: data, count: bytes.length)))
    }

    public func drain(chat: String) throws -> ChatPatch {
        let chat = Array(chat.utf8)
        return try withHandle { handle in
            let bytes = chat.withUnsafeBufferPointer { buffer in
                persona_core_drain(handle, buffer.baseAddress, buffer.count)
            }
            defer { persona_core_bytes_free(bytes) }
            guard let data = bytes.data else { throw PersonaCoreError.invalidPatch }
            return try ChatPatch.bincodeDeserialize(input: Array(UnsafeBufferPointer(start: data, count: bytes.length)))
        }
    }

    /// Decode on a background thread. Version zero means there is no completed restore to take.
    public func drainLaunch(scope: String) throws -> LaunchPatch {
        try withHandle { handle in
            let bytes = Array(scope.utf8).withUnsafeBufferPointer { buffer in
                persona_core_drain_launch(handle, buffer.baseAddress, buffer.count)
            }
            defer { persona_core_bytes_free(bytes) }
            guard let data = bytes.data else { throw PersonaCoreError.invalidPatch }
            return try LaunchPatch.bincodeDeserialize(input: Array(UnsafeBufferPointer(start: data, count: bytes.length)))
        }
    }

    /// Tests only: never wait for the worker on the UI thread or inside a host callback.
    public func flush(timeoutMilliseconds: UInt32 = 5_000) throws {
        try withHandle { handle in
            guard persona_core_flush(handle, timeoutMilliseconds) else { throw PersonaCoreError.flushTimedOut }
            let failures = callbackBox.failures.withLock { $0 }
            guard failures.isEmpty else { throw PersonaCoreError.callbackFailed(failures.joined(separator: "; ")) }
        }
    }

    public func close() {
        lock.lock()
        let handle = handle
        self.handle = nil
        lock.unlock()
        guard let handle else { return }
        if Thread.isMainThread {
            let handle = NativeHandle(raw: handle)
            DispatchQueue.global(qos: .utility).async {
                persona_core_free(handle.raw)
            }
        } else {
            persona_core_free(handle)
        }
    }

    private func withHandle<T>(_ work: (OpaquePointer) throws -> T) throws -> T {
        lock.lock()
        defer { lock.unlock() }
        guard let handle else { throw PersonaCoreError.closed }
        return try work(handle)
    }
}
