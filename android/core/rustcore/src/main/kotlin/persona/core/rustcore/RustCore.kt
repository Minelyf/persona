package persona.core.rustcore

import java.util.concurrent.atomic.AtomicLong
import persona.core.rustcore.wire.Action
import persona.core.rustcore.wire.ChatPatch
import persona.core.rustcore.wire.Config
import persona.core.rustcore.wire.CoreConfig
import persona.core.rustcore.wire.Effect
import persona.core.rustcore.wire.LaunchPatch
import persona.core.rustcore.wire.SyncCommand
import persona.core.rustcore.wire.SyncReply

/**
 * The client's side of the shared core. Both calls arrive on the core's worker thread: keep them short and hand work to
 * the client's own threads.
 */
interface CoreHost {
    /** Something changed at [version]: pull patches with [RustCore.drain] on the next frame. */
    fun changed(version: Long)

    /** Targeted wake for adapters; existing version-only hosts keep the old callback. */
    fun changedChat(chat: String, version: Long) = changed(version)

    /** A request or timer for the client to run. */
    fun run(effect: Effect)
}

/**
 * One running core (docs/plans/plan-rust-core.md). [dispatch] only queues the action's bytes, so it is safe on the main
 * thread; [drain] takes the patch the worker already built.
 */
class RustCore private constructor(bytes: ByteArray, host: CoreHost) : AutoCloseable {
    constructor(config: Config, host: CoreHost) : this(config.bincodeSerialize(), host)
    constructor(config: CoreConfig, host: CoreHost) : this(config.bincodeSerialize(), host)

    private val handle = AtomicLong(
        NativeBridge.create(HostBridge(host), bytes).also {
            check(it != 0L) { "The core did not start" }
        },
    )

    fun dispatch(action: Action): Boolean = NativeBridge.dispatch(live(), action.bincodeSerialize())

    /** Start once, then step in order on a serial background executor. Never wait in a worker callback. */
    fun sync(command: SyncCommand): SyncReply = SyncReply.bincodeDeserialize(
        checkNotNull(NativeBridge.sync(live(), command.bincodeSerialize())) { "Sync command rejected" },
    )

    /** The chat's changes since the last drain. */
    fun drain(chat: String): ChatPatch = ChatPatch.bincodeDeserialize(
        checkNotNull(NativeBridge.drain(live(), chat)) { "The core returned no patch" },
    )

    /** Pull the result of RestoreLaunch off the UI thread. Version zero means no pending restore. */
    fun drainLaunch(scope: String): LaunchPatch = LaunchPatch.bincodeDeserialize(
        checkNotNull(NativeBridge.drainLaunch(live(), scope)) { "The core returned no launch patch" },
    )

    /** Waits until queued actions are applied. For tests; never on the main thread. */
    fun flush(timeoutMillis: Int): Boolean = NativeBridge.flush(live(), timeoutMillis)

    override fun close() {
        val current = handle.getAndSet(0L)
        if (current != 0L) NativeBridge.destroy(current)
    }

    private fun live(): Long = handle.get().also { check(it != 0L) { "The core is closed" } }
}

/** What the JNI side calls, by these exact names and signatures (native/app-core/crates/persona-core-ffi/src/jni.rs). */
internal class HostBridge(private val host: CoreHost) {
    fun changed(version: Long) = host.changed(version)

    fun changedChat(chat: String, version: Long) = host.changedChat(chat, version)

    fun run(effect: ByteArray) = host.run(Effect.bincodeDeserialize(effect))
}

/** The JNI entry points of libpersona_core. */
internal object NativeBridge {
    init {
        // Unit tests load a host build; the app loads the library packaged for its ABI.
        System.getProperty("persona.core.library")?.let(System::load) ?: System.loadLibrary("persona_core")
    }

    @JvmStatic external fun create(host: HostBridge, config: ByteArray): Long

    @JvmStatic external fun dispatch(handle: Long, action: ByteArray): Boolean

    @JvmStatic external fun sync(handle: Long, command: ByteArray): ByteArray?

    @JvmStatic external fun drain(handle: Long, chat: String): ByteArray?

    @JvmStatic external fun drainLaunch(handle: Long, scope: String): ByteArray?

    @JvmStatic external fun flush(handle: Long, timeoutMillis: Int): Boolean

    @JvmStatic external fun destroy(handle: Long)

    /** Projects the source-derived WebSocket envelope. Pure diagnostic function; no runtime handle needed. */
    @JvmStatic external fun projectWireEnvelope(input: String): String

    /** Projects the Agents list from a JSON input string. Pure function, no runtime handle needed. */
    @JvmStatic external fun projectSort(input: String): String

    /** Replays a complete Agents Needs You snapshot. No JNI export in Release Android libraries. */
    @JvmStatic external fun projectNeedsYou(input: String): String

    /** Projects a session_state or hub_state fixture through the pure host adapter. No runtime handle needed. */
    @JvmStatic external fun projectState(input: String): String

    /** Projects static transcript rows into turns from a JSON input string. Pure function, no runtime handle needed. */
    @JvmStatic external fun projectTurns(input: String): String

    /** Splits streamed text into finished blocks and an unfinished tail. Pure function, no runtime handle needed. */
    @JvmStatic external fun projectStreamChunks(input: String): String

    /** Repairs only an open code fence and reports this slice's code/text end state. Pure function. */
    @JvmStatic external fun projectStreamRepair(input: String): String

    /** Removes the drawn info string of a still-open picture fence. Pure function, no runtime handle needed. */
    @JvmStatic external fun projectPlainOpenFence(input: String): String

    /** Applies one question-answer operation from a JSON input string. Pure function, no runtime handle needed. */
    @JvmStatic external fun projectAnswer(input: String): String

    /** Formats a question option's display text and recommendation flag. Pure function, no runtime handle needed. */
    @JvmStatic external fun displayAnswer(label: String): String

    /** Projects background-task calls, descriptions and notice status sequences from JSON items. Pure function. */
    @JvmStatic external fun projectTaskIndex(input: String): String

    /** Projects the viewed-image strip for the first represented work group in a lines input. Pure function. */
    @JvmStatic external fun projectViewedImages(input: String): String
}
