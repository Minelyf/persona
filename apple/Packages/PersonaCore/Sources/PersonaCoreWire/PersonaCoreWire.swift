import PersonaCoreSerde


indirect public enum Action: Hashable, Sendable {
    case openChat(chat: String, snapshot: PersonaCoreWire.ChatSnapshot)
    case closeChat(chat: String)
    case chat(chat: String, event: PersonaCoreWire.ChatEvent)
    case wirePayload(chat: String, payload: PersonaCoreWire.Payload)
    case continueFill(chat: String)
    case hubChanged(chat: String)
    case ack(chat: String, seq: UInt64)
    case addScope(id: String, path: String)
    case removeScope(id: String)
    case openChatStored(chat: String)
    case saveLaunch(scope: String, snapshot: PersonaCoreWire.LaunchSnapshot)
    case restoreLaunch(scope: String)
    case tick(now_unix: Int64)
    case flushStorage

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        switch self {
        case .openChat(let chat, let snapshot):
            try serializer.serialize_variant_index(value: 0)
            try serializer.serialize_str(value: chat)
            try snapshot.serialize(serializer: serializer)
        case .closeChat(let chat):
            try serializer.serialize_variant_index(value: 1)
            try serializer.serialize_str(value: chat)
        case .chat(let chat, let event):
            try serializer.serialize_variant_index(value: 2)
            try serializer.serialize_str(value: chat)
            try event.serialize(serializer: serializer)
        case .wirePayload(let chat, let payload):
            try serializer.serialize_variant_index(value: 3)
            try serializer.serialize_str(value: chat)
            try payload.serialize(serializer: serializer)
        case .continueFill(let chat):
            try serializer.serialize_variant_index(value: 4)
            try serializer.serialize_str(value: chat)
        case .hubChanged(let chat):
            try serializer.serialize_variant_index(value: 5)
            try serializer.serialize_str(value: chat)
        case .ack(let chat, let seq):
            try serializer.serialize_variant_index(value: 6)
            try serializer.serialize_str(value: chat)
            try serializer.serialize_u64(value: seq)
        case .addScope(let id, let path):
            try serializer.serialize_variant_index(value: 7)
            try serializer.serialize_str(value: id)
            try serializer.serialize_str(value: path)
        case .removeScope(let id):
            try serializer.serialize_variant_index(value: 8)
            try serializer.serialize_str(value: id)
        case .openChatStored(let chat):
            try serializer.serialize_variant_index(value: 9)
            try serializer.serialize_str(value: chat)
        case .saveLaunch(let scope, let snapshot):
            try serializer.serialize_variant_index(value: 10)
            try serializer.serialize_str(value: scope)
            try snapshot.serialize(serializer: serializer)
        case .restoreLaunch(let scope):
            try serializer.serialize_variant_index(value: 11)
            try serializer.serialize_str(value: scope)
        case .tick(let now_unix):
            try serializer.serialize_variant_index(value: 12)
            try serializer.serialize_i64(value: now_unix)
        case .flushStorage:
            try serializer.serialize_variant_index(value: 13)
        }
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> Action {
        let index = try deserializer.deserialize_variant_index()
        try deserializer.increase_container_depth()
        switch index {
        case 0:
            let chat = try deserializer.deserialize_str()
            let snapshot = try PersonaCoreWire.ChatSnapshot.deserialize(deserializer: deserializer)
            try deserializer.decrease_container_depth()
            return .openChat(chat: chat, snapshot: snapshot)
        case 1:
            let chat = try deserializer.deserialize_str()
            try deserializer.decrease_container_depth()
            return .closeChat(chat: chat)
        case 2:
            let chat = try deserializer.deserialize_str()
            let event = try PersonaCoreWire.ChatEvent.deserialize(deserializer: deserializer)
            try deserializer.decrease_container_depth()
            return .chat(chat: chat, event: event)
        case 3:
            let chat = try deserializer.deserialize_str()
            let payload = try PersonaCoreWire.Payload.deserialize(deserializer: deserializer)
            try deserializer.decrease_container_depth()
            return .wirePayload(chat: chat, payload: payload)
        case 4:
            let chat = try deserializer.deserialize_str()
            try deserializer.decrease_container_depth()
            return .continueFill(chat: chat)
        case 5:
            let chat = try deserializer.deserialize_str()
            try deserializer.decrease_container_depth()
            return .hubChanged(chat: chat)
        case 6:
            let chat = try deserializer.deserialize_str()
            let seq = try deserializer.deserialize_u64()
            try deserializer.decrease_container_depth()
            return .ack(chat: chat, seq: seq)
        case 7:
            let id = try deserializer.deserialize_str()
            let path = try deserializer.deserialize_str()
            try deserializer.decrease_container_depth()
            return .addScope(id: id, path: path)
        case 8:
            let id = try deserializer.deserialize_str()
            try deserializer.decrease_container_depth()
            return .removeScope(id: id)
        case 9:
            let chat = try deserializer.deserialize_str()
            try deserializer.decrease_container_depth()
            return .openChatStored(chat: chat)
        case 10:
            let scope = try deserializer.deserialize_str()
            let snapshot = try PersonaCoreWire.LaunchSnapshot.deserialize(deserializer: deserializer)
            try deserializer.decrease_container_depth()
            return .saveLaunch(scope: scope, snapshot: snapshot)
        case 11:
            let scope = try deserializer.deserialize_str()
            try deserializer.decrease_container_depth()
            return .restoreLaunch(scope: scope)
        case 12:
            let now_unix = try deserializer.deserialize_i64()
            try deserializer.decrease_container_depth()
            return .tick(now_unix: now_unix)
        case 13:
            try deserializer.decrease_container_depth()
            return .flushStorage
        default: throw DeserializationError.invalidInput(issue: "Unknown variant index for Action: \(index)")
        }
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> Action {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

indirect public enum ChatEvent: Hashable, Sendable {
    case latest(batch: PersonaCoreWire.WireBatch)
    case pushed(batch: PersonaCoreWire.WireBatch)
    case after(batch: PersonaCoreWire.WireBatch)
    case reloaded(items_json: String, history: String?, to_seq: Int64?, committed_to_seq: Int64?, has_more: Bool)
    case older(items_json: String, has_more: Bool)
    case range(fold_id: String?, items_json: String, more: Bool)
    case reconnected
    case loadOlder
    case openFold(fold_id: String)
    case fillFailed
    case olderFailed
    case rangeFailed(fold_id: String?)

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        switch self {
        case .latest(let batch):
            try serializer.serialize_variant_index(value: 0)
            try batch.serialize(serializer: serializer)
        case .pushed(let batch):
            try serializer.serialize_variant_index(value: 1)
            try batch.serialize(serializer: serializer)
        case .after(let batch):
            try serializer.serialize_variant_index(value: 2)
            try batch.serialize(serializer: serializer)
        case .reloaded(let items_json, let history, let to_seq, let committed_to_seq, let has_more):
            try serializer.serialize_variant_index(value: 3)
            try serializer.serialize_str(value: items_json)
            try serialize_option_str(value: history, serializer: serializer)
            try serialize_option_i64(value: to_seq, serializer: serializer)
            try serialize_option_i64(value: committed_to_seq, serializer: serializer)
            try serializer.serialize_bool(value: has_more)
        case .older(let items_json, let has_more):
            try serializer.serialize_variant_index(value: 4)
            try serializer.serialize_str(value: items_json)
            try serializer.serialize_bool(value: has_more)
        case .range(let fold_id, let items_json, let more):
            try serializer.serialize_variant_index(value: 5)
            try serialize_option_str(value: fold_id, serializer: serializer)
            try serializer.serialize_str(value: items_json)
            try serializer.serialize_bool(value: more)
        case .reconnected:
            try serializer.serialize_variant_index(value: 6)
        case .loadOlder:
            try serializer.serialize_variant_index(value: 7)
        case .openFold(let fold_id):
            try serializer.serialize_variant_index(value: 8)
            try serializer.serialize_str(value: fold_id)
        case .fillFailed:
            try serializer.serialize_variant_index(value: 9)
        case .olderFailed:
            try serializer.serialize_variant_index(value: 10)
        case .rangeFailed(let fold_id):
            try serializer.serialize_variant_index(value: 11)
            try serialize_option_str(value: fold_id, serializer: serializer)
        }
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> ChatEvent {
        let index = try deserializer.deserialize_variant_index()
        try deserializer.increase_container_depth()
        switch index {
        case 0:
            let batch = try PersonaCoreWire.WireBatch.deserialize(deserializer: deserializer)
            try deserializer.decrease_container_depth()
            return .latest(batch: batch)
        case 1:
            let batch = try PersonaCoreWire.WireBatch.deserialize(deserializer: deserializer)
            try deserializer.decrease_container_depth()
            return .pushed(batch: batch)
        case 2:
            let batch = try PersonaCoreWire.WireBatch.deserialize(deserializer: deserializer)
            try deserializer.decrease_container_depth()
            return .after(batch: batch)
        case 3:
            let items_json = try deserializer.deserialize_str()
            let history = try deserialize_option_str(deserializer: deserializer)
            let to_seq = try deserialize_option_i64(deserializer: deserializer)
            let committed_to_seq = try deserialize_option_i64(deserializer: deserializer)
            let has_more = try deserializer.deserialize_bool()
            try deserializer.decrease_container_depth()
            return .reloaded(items_json: items_json, history: history, to_seq: to_seq, committed_to_seq: committed_to_seq, has_more: has_more)
        case 4:
            let items_json = try deserializer.deserialize_str()
            let has_more = try deserializer.deserialize_bool()
            try deserializer.decrease_container_depth()
            return .older(items_json: items_json, has_more: has_more)
        case 5:
            let fold_id = try deserialize_option_str(deserializer: deserializer)
            let items_json = try deserializer.deserialize_str()
            let more = try deserializer.deserialize_bool()
            try deserializer.decrease_container_depth()
            return .range(fold_id: fold_id, items_json: items_json, more: more)
        case 6:
            try deserializer.decrease_container_depth()
            return .reconnected
        case 7:
            try deserializer.decrease_container_depth()
            return .loadOlder
        case 8:
            let fold_id = try deserializer.deserialize_str()
            try deserializer.decrease_container_depth()
            return .openFold(fold_id: fold_id)
        case 9:
            try deserializer.decrease_container_depth()
            return .fillFailed
        case 10:
            try deserializer.decrease_container_depth()
            return .olderFailed
        case 11:
            let fold_id = try deserialize_option_str(deserializer: deserializer)
            try deserializer.decrease_container_depth()
            return .rangeFailed(fold_id: fold_id)
        default: throw DeserializationError.invalidInput(issue: "Unknown variant index for ChatEvent: \(index)")
        }
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> ChatEvent {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

public struct ChatPatch: Hashable, Sendable {
    @Indirect public var version: UInt64
    @Indirect public var covered: Int64
    @Indirect public var history: String?
    @Indirect public var hasMore: Bool?
    @Indirect public var loadedOnce: Bool
    @Indirect public var verified: Bool
    @Indirect public var acked: UInt64?
    @Indirect public var ops: [PersonaCoreWire.ListOp]

    public init(version: UInt64, covered: Int64, history: String?, hasMore: Bool?, loadedOnce: Bool, verified: Bool, acked: UInt64?, ops: [PersonaCoreWire.ListOp]) {
        self.version = version
        self.covered = covered
        self.history = history
        self.hasMore = hasMore
        self.loadedOnce = loadedOnce
        self.verified = verified
        self.acked = acked
        self.ops = ops
    }

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        try serializer.serialize_u64(value: self.version)
        try serializer.serialize_i64(value: self.covered)
        try serialize_option_str(value: self.history, serializer: serializer)
        try serialize_option_bool(value: self.hasMore, serializer: serializer)
        try serializer.serialize_bool(value: self.loadedOnce)
        try serializer.serialize_bool(value: self.verified)
        try serialize_option_u64(value: self.acked, serializer: serializer)
        try serialize_vector_ListOp(value: self.ops, serializer: serializer)
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> ChatPatch {
        try deserializer.increase_container_depth()
        let version = try deserializer.deserialize_u64()
        let covered = try deserializer.deserialize_i64()
        let history = try deserialize_option_str(deserializer: deserializer)
        let hasMore = try deserialize_option_bool(deserializer: deserializer)
        let loadedOnce = try deserializer.deserialize_bool()
        let verified = try deserializer.deserialize_bool()
        let acked = try deserialize_option_u64(deserializer: deserializer)
        let ops = try deserialize_vector_ListOp(deserializer: deserializer)
        try deserializer.decrease_container_depth()
        return ChatPatch.init(version: version, covered: covered, history: history, hasMore: hasMore, loadedOnce: loadedOnce, verified: verified, acked: acked, ops: ops)
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> ChatPatch {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

public struct ChatSnapshot: Hashable, Sendable {
    @Indirect public var itemsJson: String
    @Indirect public var history: String?
    @Indirect public var covered: Int64
    @Indirect public var hasMore: Bool?
    @Indirect public var loadedOnce: Bool

    public init(itemsJson: String, history: String?, covered: Int64, hasMore: Bool?, loadedOnce: Bool) {
        self.itemsJson = itemsJson
        self.history = history
        self.covered = covered
        self.hasMore = hasMore
        self.loadedOnce = loadedOnce
    }

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        try serializer.serialize_str(value: self.itemsJson)
        try serialize_option_str(value: self.history, serializer: serializer)
        try serializer.serialize_i64(value: self.covered)
        try serialize_option_bool(value: self.hasMore, serializer: serializer)
        try serializer.serialize_bool(value: self.loadedOnce)
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> ChatSnapshot {
        try deserializer.increase_container_depth()
        let itemsJson = try deserializer.deserialize_str()
        let history = try deserialize_option_str(deserializer: deserializer)
        let covered = try deserializer.deserialize_i64()
        let hasMore = try deserialize_option_bool(deserializer: deserializer)
        let loadedOnce = try deserializer.deserialize_bool()
        try deserializer.decrease_container_depth()
        return ChatSnapshot.init(itemsJson: itemsJson, history: history, covered: covered, hasMore: hasMore, loadedOnce: loadedOnce)
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> ChatSnapshot {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

public struct Config: Hashable, Sendable {

    public init() {
    }

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> Config {
        try deserializer.increase_container_depth()
        try deserializer.decrease_container_depth()
        return Config.init()
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> Config {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

public struct CoreConfig: Hashable, Sendable {
    @Indirect public var scopes: [PersonaCoreWire.StorageScope]

    public init(scopes: [PersonaCoreWire.StorageScope]) {
        self.scopes = scopes
    }

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        try serialize_vector_StorageScope(value: self.scopes, serializer: serializer)
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> CoreConfig {
        try deserializer.increase_container_depth()
        let scopes = try deserialize_vector_StorageScope(deserializer: deserializer)
        try deserializer.decrease_container_depth()
        return CoreConfig.init(scopes: scopes)
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> CoreConfig {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

indirect public enum Effect: Hashable, Sendable {
    case fetch(chat: String, request: PersonaCoreWire.Request)
    case rejected(reason: String)

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        switch self {
        case .fetch(let chat, let request):
            try serializer.serialize_variant_index(value: 0)
            try serializer.serialize_str(value: chat)
            try request.serialize(serializer: serializer)
        case .rejected(let reason):
            try serializer.serialize_variant_index(value: 1)
            try serializer.serialize_str(value: reason)
        }
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> Effect {
        let index = try deserializer.deserialize_variant_index()
        try deserializer.increase_container_depth()
        switch index {
        case 0:
            let chat = try deserializer.deserialize_str()
            let request = try PersonaCoreWire.Request.deserialize(deserializer: deserializer)
            try deserializer.decrease_container_depth()
            return .fetch(chat: chat, request: request)
        case 1:
            let reason = try deserializer.deserialize_str()
            try deserializer.decrease_container_depth()
            return .rejected(reason: reason)
        default: throw DeserializationError.invalidInput(issue: "Unknown variant index for Effect: \(index)")
        }
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> Effect {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

public struct LaunchPatch: Hashable, Sendable {
    @Indirect public var version: UInt64
    @Indirect public var snapshot: PersonaCoreWire.LaunchSnapshot?

    public init(version: UInt64, snapshot: PersonaCoreWire.LaunchSnapshot?) {
        self.version = version
        self.snapshot = snapshot
    }

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        try serializer.serialize_u64(value: self.version)
        try serialize_option_LaunchSnapshot(value: self.snapshot, serializer: serializer)
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> LaunchPatch {
        try deserializer.increase_container_depth()
        let version = try deserializer.deserialize_u64()
        let snapshot = try deserialize_option_LaunchSnapshot(deserializer: deserializer)
        try deserializer.decrease_container_depth()
        return LaunchPatch.init(version: version, snapshot: snapshot)
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> LaunchPatch {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

public struct LaunchSnapshot: Hashable, Sendable {
    @Indirect public var machinesJson: String
    @Indirect public var sessionsJson: String
    @Indirect public var interactionsJson: String
    @Indirect public var assistantJson: String?
    @Indirect public var managersJson: String?
    @Indirect public var defaultManager: String?
    @Indirect public var pickedJson: String?
    @Indirect public var pickedManager: String?
    @Indirect public var savedAtUnix: Int64

    public init(machinesJson: String, sessionsJson: String, interactionsJson: String, assistantJson: String?, managersJson: String?, defaultManager: String?, pickedJson: String?, pickedManager: String?, savedAtUnix: Int64) {
        self.machinesJson = machinesJson
        self.sessionsJson = sessionsJson
        self.interactionsJson = interactionsJson
        self.assistantJson = assistantJson
        self.managersJson = managersJson
        self.defaultManager = defaultManager
        self.pickedJson = pickedJson
        self.pickedManager = pickedManager
        self.savedAtUnix = savedAtUnix
    }

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        try serializer.serialize_str(value: self.machinesJson)
        try serializer.serialize_str(value: self.sessionsJson)
        try serializer.serialize_str(value: self.interactionsJson)
        try serialize_option_str(value: self.assistantJson, serializer: serializer)
        try serialize_option_str(value: self.managersJson, serializer: serializer)
        try serialize_option_str(value: self.defaultManager, serializer: serializer)
        try serialize_option_str(value: self.pickedJson, serializer: serializer)
        try serialize_option_str(value: self.pickedManager, serializer: serializer)
        try serializer.serialize_i64(value: self.savedAtUnix)
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> LaunchSnapshot {
        try deserializer.increase_container_depth()
        let machinesJson = try deserializer.deserialize_str()
        let sessionsJson = try deserializer.deserialize_str()
        let interactionsJson = try deserializer.deserialize_str()
        let assistantJson = try deserialize_option_str(deserializer: deserializer)
        let managersJson = try deserialize_option_str(deserializer: deserializer)
        let defaultManager = try deserialize_option_str(deserializer: deserializer)
        let pickedJson = try deserialize_option_str(deserializer: deserializer)
        let pickedManager = try deserialize_option_str(deserializer: deserializer)
        let savedAtUnix = try deserializer.deserialize_i64()
        try deserializer.decrease_container_depth()
        return LaunchSnapshot.init(machinesJson: machinesJson, sessionsJson: sessionsJson, interactionsJson: interactionsJson, assistantJson: assistantJson, managersJson: managersJson, defaultManager: defaultManager, pickedJson: pickedJson, pickedManager: pickedManager, savedAtUnix: savedAtUnix)
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> LaunchSnapshot {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

indirect public enum ListOp: Hashable, Sendable {
    case remove(index: UInt32)
    case insert(index: UInt32, id: String, json: String)
    case update(index: UInt32, id: String, json: String)

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        switch self {
        case .remove(let index):
            try serializer.serialize_variant_index(value: 0)
            try serializer.serialize_u32(value: index)
        case .insert(let index, let id, let json):
            try serializer.serialize_variant_index(value: 1)
            try serializer.serialize_u32(value: index)
            try serializer.serialize_str(value: id)
            try serializer.serialize_str(value: json)
        case .update(let index, let id, let json):
            try serializer.serialize_variant_index(value: 2)
            try serializer.serialize_u32(value: index)
            try serializer.serialize_str(value: id)
            try serializer.serialize_str(value: json)
        }
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> ListOp {
        let index = try deserializer.deserialize_variant_index()
        try deserializer.increase_container_depth()
        switch index {
        case 0:
            let index = try deserializer.deserialize_u32()
            try deserializer.decrease_container_depth()
            return .remove(index: index)
        case 1:
            let index = try deserializer.deserialize_u32()
            let id = try deserializer.deserialize_str()
            let json = try deserializer.deserialize_str()
            try deserializer.decrease_container_depth()
            return .insert(index: index, id: id, json: json)
        case 2:
            let index = try deserializer.deserialize_u32()
            let id = try deserializer.deserialize_str()
            let json = try deserializer.deserialize_str()
            try deserializer.decrease_container_depth()
            return .update(index: index, id: id, json: json)
        default: throw DeserializationError.invalidInput(issue: "Unknown variant index for ListOp: \(index)")
        }
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> ListOp {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

indirect public enum Payload: Hashable, Sendable {
    case latest(body: String)
    case newer(body: String)
    case reloaded(body: String)
    case older(body: String)
    case range(fold_id: String?, body: String)
    case frame(body: String)

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        switch self {
        case .latest(let body):
            try serializer.serialize_variant_index(value: 0)
            try serializer.serialize_str(value: body)
        case .newer(let body):
            try serializer.serialize_variant_index(value: 1)
            try serializer.serialize_str(value: body)
        case .reloaded(let body):
            try serializer.serialize_variant_index(value: 2)
            try serializer.serialize_str(value: body)
        case .older(let body):
            try serializer.serialize_variant_index(value: 3)
            try serializer.serialize_str(value: body)
        case .range(let fold_id, let body):
            try serializer.serialize_variant_index(value: 4)
            try serialize_option_str(value: fold_id, serializer: serializer)
            try serializer.serialize_str(value: body)
        case .frame(let body):
            try serializer.serialize_variant_index(value: 5)
            try serializer.serialize_str(value: body)
        }
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> Payload {
        let index = try deserializer.deserialize_variant_index()
        try deserializer.increase_container_depth()
        switch index {
        case 0:
            let body = try deserializer.deserialize_str()
            try deserializer.decrease_container_depth()
            return .latest(body: body)
        case 1:
            let body = try deserializer.deserialize_str()
            try deserializer.decrease_container_depth()
            return .newer(body: body)
        case 2:
            let body = try deserializer.deserialize_str()
            try deserializer.decrease_container_depth()
            return .reloaded(body: body)
        case 3:
            let body = try deserializer.deserialize_str()
            try deserializer.decrease_container_depth()
            return .older(body: body)
        case 4:
            let fold_id = try deserialize_option_str(deserializer: deserializer)
            let body = try deserializer.deserialize_str()
            try deserializer.decrease_container_depth()
            return .range(fold_id: fold_id, body: body)
        case 5:
            let body = try deserializer.deserialize_str()
            try deserializer.decrease_container_depth()
            return .frame(body: body)
        default: throw DeserializationError.invalidInput(issue: "Unknown variant index for Payload: \(index)")
        }
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> Payload {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

indirect public enum Request: Hashable, Sendable {
    case fetchAfter(after_seq: Int64)
    case fetchLatest(fold_work: Bool)
    case subscribe(since_seq: Int64?, fold_work: Bool)
    case fetchOlder(before_seq: Int64, fold_work: Bool)
    case fetchRange(fold_id: String?, from_seq: Int64, through_seq: Int64)

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        switch self {
        case .fetchAfter(let after_seq):
            try serializer.serialize_variant_index(value: 0)
            try serializer.serialize_i64(value: after_seq)
        case .fetchLatest(let fold_work):
            try serializer.serialize_variant_index(value: 1)
            try serializer.serialize_bool(value: fold_work)
        case .subscribe(let since_seq, let fold_work):
            try serializer.serialize_variant_index(value: 2)
            try serialize_option_i64(value: since_seq, serializer: serializer)
            try serializer.serialize_bool(value: fold_work)
        case .fetchOlder(let before_seq, let fold_work):
            try serializer.serialize_variant_index(value: 3)
            try serializer.serialize_i64(value: before_seq)
            try serializer.serialize_bool(value: fold_work)
        case .fetchRange(let fold_id, let from_seq, let through_seq):
            try serializer.serialize_variant_index(value: 4)
            try serialize_option_str(value: fold_id, serializer: serializer)
            try serializer.serialize_i64(value: from_seq)
            try serializer.serialize_i64(value: through_seq)
        }
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> Request {
        let index = try deserializer.deserialize_variant_index()
        try deserializer.increase_container_depth()
        switch index {
        case 0:
            let after_seq = try deserializer.deserialize_i64()
            try deserializer.decrease_container_depth()
            return .fetchAfter(after_seq: after_seq)
        case 1:
            let fold_work = try deserializer.deserialize_bool()
            try deserializer.decrease_container_depth()
            return .fetchLatest(fold_work: fold_work)
        case 2:
            let since_seq = try deserialize_option_i64(deserializer: deserializer)
            let fold_work = try deserializer.deserialize_bool()
            try deserializer.decrease_container_depth()
            return .subscribe(since_seq: since_seq, fold_work: fold_work)
        case 3:
            let before_seq = try deserializer.deserialize_i64()
            let fold_work = try deserializer.deserialize_bool()
            try deserializer.decrease_container_depth()
            return .fetchOlder(before_seq: before_seq, fold_work: fold_work)
        case 4:
            let fold_id = try deserialize_option_str(deserializer: deserializer)
            let from_seq = try deserializer.deserialize_i64()
            let through_seq = try deserializer.deserialize_i64()
            try deserializer.decrease_container_depth()
            return .fetchRange(fold_id: fold_id, from_seq: from_seq, through_seq: through_seq)
        default: throw DeserializationError.invalidInput(issue: "Unknown variant index for Request: \(index)")
        }
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> Request {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

public struct StorageScope: Hashable, Sendable {
    @Indirect public var id: String
    @Indirect public var path: String

    public init(id: String, path: String) {
        self.id = id
        self.path = path
    }

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        try serializer.serialize_str(value: self.id)
        try serializer.serialize_str(value: self.path)
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> StorageScope {
        try deserializer.increase_container_depth()
        let id = try deserializer.deserialize_str()
        let path = try deserializer.deserialize_str()
        try deserializer.decrease_container_depth()
        return StorageScope.init(id: id, path: path)
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> StorageScope {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

indirect public enum SyncCommand: Hashable, Sendable {
    case start(features: String)
    case step(now: UInt64, input: PersonaCoreWire.SyncInput, inspect: Bool)

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        switch self {
        case .start(let features):
            try serializer.serialize_variant_index(value: 0)
            try serializer.serialize_str(value: features)
        case .step(let now, let input, let inspect):
            try serializer.serialize_variant_index(value: 1)
            try serializer.serialize_u64(value: now)
            try input.serialize(serializer: serializer)
            try serializer.serialize_bool(value: inspect)
        }
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> SyncCommand {
        let index = try deserializer.deserialize_variant_index()
        try deserializer.increase_container_depth()
        switch index {
        case 0:
            let features = try deserializer.deserialize_str()
            try deserializer.decrease_container_depth()
            return .start(features: features)
        case 1:
            let now = try deserializer.deserialize_u64()
            let input = try PersonaCoreWire.SyncInput.deserialize(deserializer: deserializer)
            let inspect = try deserializer.deserialize_bool()
            try deserializer.decrease_container_depth()
            return .step(now: now, input: input, inspect: inspect)
        default: throw DeserializationError.invalidInput(issue: "Unknown variant index for SyncCommand: \(index)")
        }
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> SyncCommand {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

public struct SyncConfig: Hashable, Sendable {
    @Indirect public var hub: UInt64
    @Indirect public var credential: UInt64

    public init(hub: UInt64, credential: UInt64) {
        self.hub = hub
        self.credential = credential
    }

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        try serializer.serialize_u64(value: self.hub)
        try serializer.serialize_u64(value: self.credential)
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> SyncConfig {
        try deserializer.increase_container_depth()
        let hub = try deserializer.deserialize_u64()
        let credential = try deserializer.deserialize_u64()
        try deserializer.decrease_container_depth()
        return SyncConfig.init(hub: hub, credential: credential)
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> SyncConfig {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

public struct SyncCursor: Hashable, Sendable {
    @Indirect public var stream: String
    @Indirect public var seq: Int64

    public init(stream: String, seq: Int64) {
        self.stream = stream
        self.seq = seq
    }

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        try serializer.serialize_str(value: self.stream)
        try serializer.serialize_i64(value: self.seq)
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> SyncCursor {
        try deserializer.increase_container_depth()
        let stream = try deserializer.deserialize_str()
        let seq = try deserializer.deserialize_i64()
        try deserializer.decrease_container_depth()
        return SyncCursor.init(stream: stream, seq: seq)
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> SyncCursor {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

public struct SyncDrop: Hashable, Sendable {
    @Indirect public var origin: UInt64
    @Indirect public var since: UInt64
    @Indirect public var restart: Bool
    @Indirect public var fastTries: UInt32
    @Indirect public var tries: UInt32
    @Indirect public var graceOver: Bool

    public init(origin: UInt64, since: UInt64, restart: Bool, fastTries: UInt32, tries: UInt32, graceOver: Bool) {
        self.origin = origin
        self.since = since
        self.restart = restart
        self.fastTries = fastTries
        self.tries = tries
        self.graceOver = graceOver
    }

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        try serializer.serialize_u64(value: self.origin)
        try serializer.serialize_u64(value: self.since)
        try serializer.serialize_bool(value: self.restart)
        try serializer.serialize_u32(value: self.fastTries)
        try serializer.serialize_u32(value: self.tries)
        try serializer.serialize_bool(value: self.graceOver)
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> SyncDrop {
        try deserializer.increase_container_depth()
        let origin = try deserializer.deserialize_u64()
        let since = try deserializer.deserialize_u64()
        let restart = try deserializer.deserialize_bool()
        let fastTries = try deserializer.deserialize_u32()
        let tries = try deserializer.deserialize_u32()
        let graceOver = try deserializer.deserialize_bool()
        try deserializer.decrease_container_depth()
        return SyncDrop.init(origin: origin, since: since, restart: restart, fastTries: fastTries, tries: tries, graceOver: graceOver)
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> SyncDrop {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

indirect public enum SyncEffect: Hashable, Sendable {
    case openSocket(generation: UInt64, config: PersonaCoreWire.SyncConfig, query: [[String]])
    case closeSocket(generation: UInt64, code: UInt16)
    case sendWs(generation: UInt64, message: PersonaCoreWire.SyncMessage)
    case didConnect(generation: UInt64, refetch: Bool)
    case ping(generation: UInt64)
    case schedule(timer: PersonaCoreWire.SyncTimer)
    case cancelTimer(timer: PersonaCoreWire.SyncTimer)
    case showPhase(phase: PersonaCoreWire.SyncPhase)

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        switch self {
        case .openSocket(let generation, let config, let query):
            try serializer.serialize_variant_index(value: 0)
            try serializer.serialize_u64(value: generation)
            try config.serialize(serializer: serializer)
            try serialize_vector_array2_str_array(value: query, serializer: serializer)
        case .closeSocket(let generation, let code):
            try serializer.serialize_variant_index(value: 1)
            try serializer.serialize_u64(value: generation)
            try serializer.serialize_u16(value: code)
        case .sendWs(let generation, let message):
            try serializer.serialize_variant_index(value: 2)
            try serializer.serialize_u64(value: generation)
            try message.serialize(serializer: serializer)
        case .didConnect(let generation, let refetch):
            try serializer.serialize_variant_index(value: 3)
            try serializer.serialize_u64(value: generation)
            try serializer.serialize_bool(value: refetch)
        case .ping(let generation):
            try serializer.serialize_variant_index(value: 4)
            try serializer.serialize_u64(value: generation)
        case .schedule(let timer):
            try serializer.serialize_variant_index(value: 5)
            try timer.serialize(serializer: serializer)
        case .cancelTimer(let timer):
            try serializer.serialize_variant_index(value: 6)
            try timer.serialize(serializer: serializer)
        case .showPhase(let phase):
            try serializer.serialize_variant_index(value: 7)
            try phase.serialize(serializer: serializer)
        }
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> SyncEffect {
        let index = try deserializer.deserialize_variant_index()
        try deserializer.increase_container_depth()
        switch index {
        case 0:
            let generation = try deserializer.deserialize_u64()
            let config = try PersonaCoreWire.SyncConfig.deserialize(deserializer: deserializer)
            let query = try deserialize_vector_array2_str_array(deserializer: deserializer)
            try deserializer.decrease_container_depth()
            return .openSocket(generation: generation, config: config, query: query)
        case 1:
            let generation = try deserializer.deserialize_u64()
            let code = try deserializer.deserialize_u16()
            try deserializer.decrease_container_depth()
            return .closeSocket(generation: generation, code: code)
        case 2:
            let generation = try deserializer.deserialize_u64()
            let message = try PersonaCoreWire.SyncMessage.deserialize(deserializer: deserializer)
            try deserializer.decrease_container_depth()
            return .sendWs(generation: generation, message: message)
        case 3:
            let generation = try deserializer.deserialize_u64()
            let refetch = try deserializer.deserialize_bool()
            try deserializer.decrease_container_depth()
            return .didConnect(generation: generation, refetch: refetch)
        case 4:
            let generation = try deserializer.deserialize_u64()
            try deserializer.decrease_container_depth()
            return .ping(generation: generation)
        case 5:
            let timer = try PersonaCoreWire.SyncTimer.deserialize(deserializer: deserializer)
            try deserializer.decrease_container_depth()
            return .schedule(timer: timer)
        case 6:
            let timer = try PersonaCoreWire.SyncTimer.deserialize(deserializer: deserializer)
            try deserializer.decrease_container_depth()
            return .cancelTimer(timer: timer)
        case 7:
            let phase = try PersonaCoreWire.SyncPhase.deserialize(deserializer: deserializer)
            try deserializer.decrease_container_depth()
            return .showPhase(phase: phase)
        default: throw DeserializationError.invalidInput(issue: "Unknown variant index for SyncEffect: \(index)")
        }
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> SyncEffect {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

indirect public enum SyncFrameKind: Hashable, Sendable {
    case hello
    case broadcast
    case restarting
    case privateExtension

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        switch self {
        case .hello:
            try serializer.serialize_variant_index(value: 0)
        case .broadcast:
            try serializer.serialize_variant_index(value: 1)
        case .restarting:
            try serializer.serialize_variant_index(value: 2)
        case .privateExtension:
            try serializer.serialize_variant_index(value: 3)
        }
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> SyncFrameKind {
        let index = try deserializer.deserialize_variant_index()
        try deserializer.increase_container_depth()
        switch index {
        case 0:
            try deserializer.decrease_container_depth()
            return .hello
        case 1:
            try deserializer.decrease_container_depth()
            return .broadcast
        case 2:
            try deserializer.decrease_container_depth()
            return .restarting
        case 3:
            try deserializer.decrease_container_depth()
            return .privateExtension
        default: throw DeserializationError.invalidInput(issue: "Unknown variant index for SyncFrameKind: \(index)")
        }
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> SyncFrameKind {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

public struct SyncFrameMeta: Hashable, Sendable {
    @Indirect public var kind: PersonaCoreWire.SyncFrameKind
    @Indirect public var stream: String?
    @Indirect public var seq: Int64?
    @Indirect public var resumed: Bool

    public init(kind: PersonaCoreWire.SyncFrameKind, stream: String?, seq: Int64?, resumed: Bool) {
        self.kind = kind
        self.stream = stream
        self.seq = seq
        self.resumed = resumed
    }

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        try self.kind.serialize(serializer: serializer)
        try serialize_option_str(value: self.stream, serializer: serializer)
        try serialize_option_i64(value: self.seq, serializer: serializer)
        try serializer.serialize_bool(value: self.resumed)
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> SyncFrameMeta {
        try deserializer.increase_container_depth()
        let kind = try PersonaCoreWire.SyncFrameKind.deserialize(deserializer: deserializer)
        let stream = try deserialize_option_str(deserializer: deserializer)
        let seq = try deserialize_option_i64(deserializer: deserializer)
        let resumed = try deserializer.deserialize_bool()
        try deserializer.decrease_container_depth()
        return SyncFrameMeta.init(kind: kind, stream: stream, seq: seq, resumed: resumed)
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> SyncFrameMeta {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

indirect public enum SyncInput: Hashable, Sendable {
    case connect(config: PersonaCoreWire.SyncConfig)
    case renewCredential(old: UInt64, new: UInt64)
    case foreground
    case background
    case wakePush
    case ensureConnected
    case reconnectNow
    case networkPath(up: Bool)
    case frame(generation: UInt64, meta: PersonaCoreWire.SyncFrameMeta)
    case socketHealth(generation: UInt64, stalled: Bool)
    case socketFailed(generation: UInt64, close_code: UInt16?, http_status: UInt16?, closed_quiet: Bool, jitter: Double)
    case tick(timer: PersonaCoreWire.SyncTimer)

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        switch self {
        case .connect(let config):
            try serializer.serialize_variant_index(value: 0)
            try config.serialize(serializer: serializer)
        case .renewCredential(let old, let new):
            try serializer.serialize_variant_index(value: 1)
            try serializer.serialize_u64(value: old)
            try serializer.serialize_u64(value: new)
        case .foreground:
            try serializer.serialize_variant_index(value: 2)
        case .background:
            try serializer.serialize_variant_index(value: 3)
        case .wakePush:
            try serializer.serialize_variant_index(value: 4)
        case .ensureConnected:
            try serializer.serialize_variant_index(value: 5)
        case .reconnectNow:
            try serializer.serialize_variant_index(value: 6)
        case .networkPath(let up):
            try serializer.serialize_variant_index(value: 7)
            try serializer.serialize_bool(value: up)
        case .frame(let generation, let meta):
            try serializer.serialize_variant_index(value: 8)
            try serializer.serialize_u64(value: generation)
            try meta.serialize(serializer: serializer)
        case .socketHealth(let generation, let stalled):
            try serializer.serialize_variant_index(value: 9)
            try serializer.serialize_u64(value: generation)
            try serializer.serialize_bool(value: stalled)
        case .socketFailed(let generation, let close_code, let http_status, let closed_quiet, let jitter):
            try serializer.serialize_variant_index(value: 10)
            try serializer.serialize_u64(value: generation)
            try serialize_option_u16(value: close_code, serializer: serializer)
            try serialize_option_u16(value: http_status, serializer: serializer)
            try serializer.serialize_bool(value: closed_quiet)
            try serializer.serialize_f64(value: jitter)
        case .tick(let timer):
            try serializer.serialize_variant_index(value: 11)
            try timer.serialize(serializer: serializer)
        }
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> SyncInput {
        let index = try deserializer.deserialize_variant_index()
        try deserializer.increase_container_depth()
        switch index {
        case 0:
            let config = try PersonaCoreWire.SyncConfig.deserialize(deserializer: deserializer)
            try deserializer.decrease_container_depth()
            return .connect(config: config)
        case 1:
            let old = try deserializer.deserialize_u64()
            let new = try deserializer.deserialize_u64()
            try deserializer.decrease_container_depth()
            return .renewCredential(old: old, new: new)
        case 2:
            try deserializer.decrease_container_depth()
            return .foreground
        case 3:
            try deserializer.decrease_container_depth()
            return .background
        case 4:
            try deserializer.decrease_container_depth()
            return .wakePush
        case 5:
            try deserializer.decrease_container_depth()
            return .ensureConnected
        case 6:
            try deserializer.decrease_container_depth()
            return .reconnectNow
        case 7:
            let up = try deserializer.deserialize_bool()
            try deserializer.decrease_container_depth()
            return .networkPath(up: up)
        case 8:
            let generation = try deserializer.deserialize_u64()
            let meta = try PersonaCoreWire.SyncFrameMeta.deserialize(deserializer: deserializer)
            try deserializer.decrease_container_depth()
            return .frame(generation: generation, meta: meta)
        case 9:
            let generation = try deserializer.deserialize_u64()
            let stalled = try deserializer.deserialize_bool()
            try deserializer.decrease_container_depth()
            return .socketHealth(generation: generation, stalled: stalled)
        case 10:
            let generation = try deserializer.deserialize_u64()
            let close_code = try deserialize_option_u16(deserializer: deserializer)
            let http_status = try deserialize_option_u16(deserializer: deserializer)
            let closed_quiet = try deserializer.deserialize_bool()
            let jitter = try deserializer.deserialize_f64()
            try deserializer.decrease_container_depth()
            return .socketFailed(generation: generation, close_code: close_code, http_status: http_status, closed_quiet: closed_quiet, jitter: jitter)
        case 11:
            let timer = try PersonaCoreWire.SyncTimer.deserialize(deserializer: deserializer)
            try deserializer.decrease_container_depth()
            return .tick(timer: timer)
        default: throw DeserializationError.invalidInput(issue: "Unknown variant index for SyncInput: \(index)")
        }
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> SyncInput {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

indirect public enum SyncMessage: Hashable, Sendable {
    case clientHello

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        switch self {
        case .clientHello:
            try serializer.serialize_variant_index(value: 0)
        }
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> SyncMessage {
        let index = try deserializer.deserialize_variant_index()
        try deserializer.increase_container_depth()
        switch index {
        case 0:
            try deserializer.decrease_container_depth()
            return .clientHello
        default: throw DeserializationError.invalidInput(issue: "Unknown variant index for SyncMessage: \(index)")
        }
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> SyncMessage {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

indirect public enum SyncPhase: Hashable, Sendable {
    case online
    case waiting
    case connecting
    case rejected

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        switch self {
        case .online:
            try serializer.serialize_variant_index(value: 0)
        case .waiting:
            try serializer.serialize_variant_index(value: 1)
        case .connecting:
            try serializer.serialize_variant_index(value: 2)
        case .rejected:
            try serializer.serialize_variant_index(value: 3)
        }
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> SyncPhase {
        let index = try deserializer.deserialize_variant_index()
        try deserializer.increase_container_depth()
        switch index {
        case 0:
            try deserializer.decrease_container_depth()
            return .online
        case 1:
            try deserializer.decrease_container_depth()
            return .waiting
        case 2:
            try deserializer.decrease_container_depth()
            return .connecting
        case 3:
            try deserializer.decrease_container_depth()
            return .rejected
        default: throw DeserializationError.invalidInput(issue: "Unknown variant index for SyncPhase: \(index)")
        }
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> SyncPhase {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

public struct SyncReply: Hashable, Sendable {
    @Indirect public var state: PersonaCoreWire.SyncState?
    @Indirect public var actions: [PersonaCoreWire.SyncEffect]

    public init(state: PersonaCoreWire.SyncState?, actions: [PersonaCoreWire.SyncEffect]) {
        self.state = state
        self.actions = actions
    }

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        try serialize_option_SyncState(value: self.state, serializer: serializer)
        try serialize_vector_SyncEffect(value: self.actions, serializer: serializer)
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> SyncReply {
        try deserializer.increase_container_depth()
        let state = try deserialize_option_SyncState(deserializer: deserializer)
        let actions = try deserialize_vector_SyncEffect(deserializer: deserializer)
        try deserializer.decrease_container_depth()
        return SyncReply.init(state: state, actions: actions)
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> SyncReply {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

indirect public enum SyncSocket: Hashable, Sendable {
    case idle
    case connecting
    case connected
    case failed

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        switch self {
        case .idle:
            try serializer.serialize_variant_index(value: 0)
        case .connecting:
            try serializer.serialize_variant_index(value: 1)
        case .connected:
            try serializer.serialize_variant_index(value: 2)
        case .failed:
            try serializer.serialize_variant_index(value: 3)
        }
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> SyncSocket {
        let index = try deserializer.deserialize_variant_index()
        try deserializer.increase_container_depth()
        switch index {
        case 0:
            try deserializer.decrease_container_depth()
            return .idle
        case 1:
            try deserializer.decrease_container_depth()
            return .connecting
        case 2:
            try deserializer.decrease_container_depth()
            return .connected
        case 3:
            try deserializer.decrease_container_depth()
            return .failed
        default: throw DeserializationError.invalidInput(issue: "Unknown variant index for SyncSocket: \(index)")
        }
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> SyncSocket {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

public struct SyncState: Hashable, Sendable {
    @Indirect public var config: PersonaCoreWire.SyncConfig?
    @Indirect public var socket: PersonaCoreWire.SyncSocket
    @Indirect public var generation: UInt64
    @Indirect public var cursor: PersonaCoreWire.SyncCursor?
    @Indirect public var resumed: Bool
    @Indirect public var stalled: Bool
    @Indirect public var rejected: Bool
    @Indirect public var restartNotice: Bool
    @Indirect public var backoffMs: UInt64
    @Indirect public var drop: PersonaCoreWire.SyncDrop?
    @Indirect public var background: Bool
    @Indirect public var suspended: Bool
    @Indirect public var networkUp: Bool
    @Indirect public var shown: PersonaCoreWire.SyncPhase
    @Indirect public var timerSerial: UInt64
    @Indirect public var timers: [PersonaCoreWire.SyncTimer]

    public init(config: PersonaCoreWire.SyncConfig?, socket: PersonaCoreWire.SyncSocket, generation: UInt64, cursor: PersonaCoreWire.SyncCursor?, resumed: Bool, stalled: Bool, rejected: Bool, restartNotice: Bool, backoffMs: UInt64, drop: PersonaCoreWire.SyncDrop?, background: Bool, suspended: Bool, networkUp: Bool, shown: PersonaCoreWire.SyncPhase, timerSerial: UInt64, timers: [PersonaCoreWire.SyncTimer]) {
        self.config = config
        self.socket = socket
        self.generation = generation
        self.cursor = cursor
        self.resumed = resumed
        self.stalled = stalled
        self.rejected = rejected
        self.restartNotice = restartNotice
        self.backoffMs = backoffMs
        self.drop = drop
        self.background = background
        self.suspended = suspended
        self.networkUp = networkUp
        self.shown = shown
        self.timerSerial = timerSerial
        self.timers = timers
    }

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        try serialize_option_SyncConfig(value: self.config, serializer: serializer)
        try self.socket.serialize(serializer: serializer)
        try serializer.serialize_u64(value: self.generation)
        try serialize_option_SyncCursor(value: self.cursor, serializer: serializer)
        try serializer.serialize_bool(value: self.resumed)
        try serializer.serialize_bool(value: self.stalled)
        try serializer.serialize_bool(value: self.rejected)
        try serializer.serialize_bool(value: self.restartNotice)
        try serializer.serialize_u64(value: self.backoffMs)
        try serialize_option_SyncDrop(value: self.drop, serializer: serializer)
        try serializer.serialize_bool(value: self.background)
        try serializer.serialize_bool(value: self.suspended)
        try serializer.serialize_bool(value: self.networkUp)
        try self.shown.serialize(serializer: serializer)
        try serializer.serialize_u64(value: self.timerSerial)
        try serialize_vector_SyncTimer(value: self.timers, serializer: serializer)
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> SyncState {
        try deserializer.increase_container_depth()
        let config = try deserialize_option_SyncConfig(deserializer: deserializer)
        let socket = try PersonaCoreWire.SyncSocket.deserialize(deserializer: deserializer)
        let generation = try deserializer.deserialize_u64()
        let cursor = try deserialize_option_SyncCursor(deserializer: deserializer)
        let resumed = try deserializer.deserialize_bool()
        let stalled = try deserializer.deserialize_bool()
        let rejected = try deserializer.deserialize_bool()
        let restartNotice = try deserializer.deserialize_bool()
        let backoffMs = try deserializer.deserialize_u64()
        let drop = try deserialize_option_SyncDrop(deserializer: deserializer)
        let background = try deserializer.deserialize_bool()
        let suspended = try deserializer.deserialize_bool()
        let networkUp = try deserializer.deserialize_bool()
        let shown = try PersonaCoreWire.SyncPhase.deserialize(deserializer: deserializer)
        let timerSerial = try deserializer.deserialize_u64()
        let timers = try deserialize_vector_SyncTimer(deserializer: deserializer)
        try deserializer.decrease_container_depth()
        return SyncState.init(config: config, socket: socket, generation: generation, cursor: cursor, resumed: resumed, stalled: stalled, rejected: rejected, restartNotice: restartNotice, backoffMs: backoffMs, drop: drop, background: background, suspended: suspended, networkUp: networkUp, shown: shown, timerSerial: timerSerial, timers: timers)
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> SyncState {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

public struct SyncTimer: Hashable, Sendable {
    @Indirect public var kind: PersonaCoreWire.SyncTimerKind
    @Indirect public var id: UInt64
    @Indirect public var at: UInt64

    public init(kind: PersonaCoreWire.SyncTimerKind, id: UInt64, at: UInt64) {
        self.kind = kind
        self.id = id
        self.at = at
    }

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        try self.kind.serialize(serializer: serializer)
        try serializer.serialize_u64(value: self.id)
        try serializer.serialize_u64(value: self.at)
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> SyncTimer {
        try deserializer.increase_container_depth()
        let kind = try PersonaCoreWire.SyncTimerKind.deserialize(deserializer: deserializer)
        let id = try deserializer.deserialize_u64()
        let at = try deserializer.deserialize_u64()
        try deserializer.decrease_container_depth()
        return SyncTimer.init(kind: kind, id: id, at: at)
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> SyncTimer {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

indirect public enum SyncTimerKind: Hashable, Sendable {
    case reconnect
    case grace
    case phase
    case suspend

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        switch self {
        case .reconnect:
            try serializer.serialize_variant_index(value: 0)
        case .grace:
            try serializer.serialize_variant_index(value: 1)
        case .phase:
            try serializer.serialize_variant_index(value: 2)
        case .suspend:
            try serializer.serialize_variant_index(value: 3)
        }
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> SyncTimerKind {
        let index = try deserializer.deserialize_variant_index()
        try deserializer.increase_container_depth()
        switch index {
        case 0:
            try deserializer.decrease_container_depth()
            return .reconnect
        case 1:
            try deserializer.decrease_container_depth()
            return .grace
        case 2:
            try deserializer.decrease_container_depth()
            return .phase
        case 3:
            try deserializer.decrease_container_depth()
            return .suspend
        default: throw DeserializationError.invalidInput(issue: "Unknown variant index for SyncTimerKind: \(index)")
        }
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> SyncTimerKind {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

public struct WireBatch: Hashable, Sendable {
    @Indirect public var itemsJson: String
    @Indirect public var history: String?
    @Indirect public var fromSeq: Int64?
    @Indirect public var toSeq: Int64?
    @Indirect public var committedToSeq: Int64?
    @Indirect public var backlog: Bool
    @Indirect public var hasMore: Bool?
    @Indirect public var moreAfter: Bool

    public init(itemsJson: String, history: String?, fromSeq: Int64?, toSeq: Int64?, committedToSeq: Int64?, backlog: Bool, hasMore: Bool?, moreAfter: Bool) {
        self.itemsJson = itemsJson
        self.history = history
        self.fromSeq = fromSeq
        self.toSeq = toSeq
        self.committedToSeq = committedToSeq
        self.backlog = backlog
        self.hasMore = hasMore
        self.moreAfter = moreAfter
    }

    public func serialize<S: Serializer>(serializer: S) throws {
        try serializer.increase_container_depth()
        try serializer.serialize_str(value: self.itemsJson)
        try serialize_option_str(value: self.history, serializer: serializer)
        try serialize_option_i64(value: self.fromSeq, serializer: serializer)
        try serialize_option_i64(value: self.toSeq, serializer: serializer)
        try serialize_option_i64(value: self.committedToSeq, serializer: serializer)
        try serializer.serialize_bool(value: self.backlog)
        try serialize_option_bool(value: self.hasMore, serializer: serializer)
        try serializer.serialize_bool(value: self.moreAfter)
        try serializer.decrease_container_depth()
    }

    public func bincodeSerialize() throws -> [UInt8] {
        let serializer = BincodeSerializer.init();
        try self.serialize(serializer: serializer)
        return serializer.get_bytes()
    }

    public static func deserialize<D: Deserializer>(deserializer: D) throws -> WireBatch {
        try deserializer.increase_container_depth()
        let itemsJson = try deserializer.deserialize_str()
        let history = try deserialize_option_str(deserializer: deserializer)
        let fromSeq = try deserialize_option_i64(deserializer: deserializer)
        let toSeq = try deserialize_option_i64(deserializer: deserializer)
        let committedToSeq = try deserialize_option_i64(deserializer: deserializer)
        let backlog = try deserializer.deserialize_bool()
        let hasMore = try deserialize_option_bool(deserializer: deserializer)
        let moreAfter = try deserializer.deserialize_bool()
        try deserializer.decrease_container_depth()
        return WireBatch.init(itemsJson: itemsJson, history: history, fromSeq: fromSeq, toSeq: toSeq, committedToSeq: committedToSeq, backlog: backlog, hasMore: hasMore, moreAfter: moreAfter)
    }

    public static func bincodeDeserialize(input: [UInt8]) throws -> WireBatch {
        let deserializer = BincodeDeserializer.init(input: input);
        let obj = try deserialize(deserializer: deserializer)
        if deserializer.get_buffer_offset() < input.count {
            throw DeserializationError.invalidInput(issue: "Some input bytes were not read")
        }
        return obj
    }
}

func serialize_array2_str_array<S: Serializer>(value: [String], serializer: S) throws {
    guard value.count == 2 else { throw SerializationError.invalidValue(issue: "Expected a string pair") }
    for item in value {
        try serializer.serialize_str(value: item)
    }
}

func deserialize_array2_str_array<D: Deserializer>(deserializer: D) throws -> [String] {
    var obj : [String] = []
    for _ in 0..<2 {
        obj.append(try deserializer.deserialize_str())
    }
    return obj
}

func serialize_option_LaunchSnapshot<S: Serializer>(value: PersonaCoreWire.LaunchSnapshot?, serializer: S) throws {
    if let value = value {
        try serializer.serialize_option_tag(value: true)
        try value.serialize(serializer: serializer)
    } else {
        try serializer.serialize_option_tag(value: false)
    }
}

func deserialize_option_LaunchSnapshot<D: Deserializer>(deserializer: D) throws -> PersonaCoreWire.LaunchSnapshot? {
    let tag = try deserializer.deserialize_option_tag()
    if tag {
        return try PersonaCoreWire.LaunchSnapshot.deserialize(deserializer: deserializer)
    } else {
        return nil
    }
}

func serialize_option_SyncConfig<S: Serializer>(value: PersonaCoreWire.SyncConfig?, serializer: S) throws {
    if let value = value {
        try serializer.serialize_option_tag(value: true)
        try value.serialize(serializer: serializer)
    } else {
        try serializer.serialize_option_tag(value: false)
    }
}

func deserialize_option_SyncConfig<D: Deserializer>(deserializer: D) throws -> PersonaCoreWire.SyncConfig? {
    let tag = try deserializer.deserialize_option_tag()
    if tag {
        return try PersonaCoreWire.SyncConfig.deserialize(deserializer: deserializer)
    } else {
        return nil
    }
}

func serialize_option_SyncCursor<S: Serializer>(value: PersonaCoreWire.SyncCursor?, serializer: S) throws {
    if let value = value {
        try serializer.serialize_option_tag(value: true)
        try value.serialize(serializer: serializer)
    } else {
        try serializer.serialize_option_tag(value: false)
    }
}

func deserialize_option_SyncCursor<D: Deserializer>(deserializer: D) throws -> PersonaCoreWire.SyncCursor? {
    let tag = try deserializer.deserialize_option_tag()
    if tag {
        return try PersonaCoreWire.SyncCursor.deserialize(deserializer: deserializer)
    } else {
        return nil
    }
}

func serialize_option_SyncDrop<S: Serializer>(value: PersonaCoreWire.SyncDrop?, serializer: S) throws {
    if let value = value {
        try serializer.serialize_option_tag(value: true)
        try value.serialize(serializer: serializer)
    } else {
        try serializer.serialize_option_tag(value: false)
    }
}

func deserialize_option_SyncDrop<D: Deserializer>(deserializer: D) throws -> PersonaCoreWire.SyncDrop? {
    let tag = try deserializer.deserialize_option_tag()
    if tag {
        return try PersonaCoreWire.SyncDrop.deserialize(deserializer: deserializer)
    } else {
        return nil
    }
}

func serialize_option_SyncState<S: Serializer>(value: PersonaCoreWire.SyncState?, serializer: S) throws {
    if let value = value {
        try serializer.serialize_option_tag(value: true)
        try value.serialize(serializer: serializer)
    } else {
        try serializer.serialize_option_tag(value: false)
    }
}

func deserialize_option_SyncState<D: Deserializer>(deserializer: D) throws -> PersonaCoreWire.SyncState? {
    let tag = try deserializer.deserialize_option_tag()
    if tag {
        return try PersonaCoreWire.SyncState.deserialize(deserializer: deserializer)
    } else {
        return nil
    }
}

func serialize_option_bool<S: Serializer>(value: Bool?, serializer: S) throws {
    if let value = value {
        try serializer.serialize_option_tag(value: true)
        try serializer.serialize_bool(value: value)
    } else {
        try serializer.serialize_option_tag(value: false)
    }
}

func deserialize_option_bool<D: Deserializer>(deserializer: D) throws -> Bool? {
    let tag = try deserializer.deserialize_option_tag()
    if tag {
        return try deserializer.deserialize_bool()
    } else {
        return nil
    }
}

func serialize_option_i64<S: Serializer>(value: Int64?, serializer: S) throws {
    if let value = value {
        try serializer.serialize_option_tag(value: true)
        try serializer.serialize_i64(value: value)
    } else {
        try serializer.serialize_option_tag(value: false)
    }
}

func deserialize_option_i64<D: Deserializer>(deserializer: D) throws -> Int64? {
    let tag = try deserializer.deserialize_option_tag()
    if tag {
        return try deserializer.deserialize_i64()
    } else {
        return nil
    }
}

func serialize_option_str<S: Serializer>(value: String?, serializer: S) throws {
    if let value = value {
        try serializer.serialize_option_tag(value: true)
        try serializer.serialize_str(value: value)
    } else {
        try serializer.serialize_option_tag(value: false)
    }
}

func deserialize_option_str<D: Deserializer>(deserializer: D) throws -> String? {
    let tag = try deserializer.deserialize_option_tag()
    if tag {
        return try deserializer.deserialize_str()
    } else {
        return nil
    }
}

func serialize_option_u16<S: Serializer>(value: UInt16?, serializer: S) throws {
    if let value = value {
        try serializer.serialize_option_tag(value: true)
        try serializer.serialize_u16(value: value)
    } else {
        try serializer.serialize_option_tag(value: false)
    }
}

func deserialize_option_u16<D: Deserializer>(deserializer: D) throws -> UInt16? {
    let tag = try deserializer.deserialize_option_tag()
    if tag {
        return try deserializer.deserialize_u16()
    } else {
        return nil
    }
}

func serialize_option_u64<S: Serializer>(value: UInt64?, serializer: S) throws {
    if let value = value {
        try serializer.serialize_option_tag(value: true)
        try serializer.serialize_u64(value: value)
    } else {
        try serializer.serialize_option_tag(value: false)
    }
}

func deserialize_option_u64<D: Deserializer>(deserializer: D) throws -> UInt64? {
    let tag = try deserializer.deserialize_option_tag()
    if tag {
        return try deserializer.deserialize_u64()
    } else {
        return nil
    }
}

func serialize_vector_ListOp<S: Serializer>(value: [PersonaCoreWire.ListOp], serializer: S) throws {
    try serializer.serialize_len(value: value.count)
    for item in value {
        try item.serialize(serializer: serializer)
    }
}

func deserialize_vector_ListOp<D: Deserializer>(deserializer: D) throws -> [PersonaCoreWire.ListOp] {
    let length = try deserializer.deserialize_len()
    var obj : [PersonaCoreWire.ListOp] = []
    for _ in 0..<length {
        obj.append(try PersonaCoreWire.ListOp.deserialize(deserializer: deserializer))
    }
    return obj
}

func serialize_vector_StorageScope<S: Serializer>(value: [PersonaCoreWire.StorageScope], serializer: S) throws {
    try serializer.serialize_len(value: value.count)
    for item in value {
        try item.serialize(serializer: serializer)
    }
}

func deserialize_vector_StorageScope<D: Deserializer>(deserializer: D) throws -> [PersonaCoreWire.StorageScope] {
    let length = try deserializer.deserialize_len()
    var obj : [PersonaCoreWire.StorageScope] = []
    for _ in 0..<length {
        obj.append(try PersonaCoreWire.StorageScope.deserialize(deserializer: deserializer))
    }
    return obj
}

func serialize_vector_SyncEffect<S: Serializer>(value: [PersonaCoreWire.SyncEffect], serializer: S) throws {
    try serializer.serialize_len(value: value.count)
    for item in value {
        try item.serialize(serializer: serializer)
    }
}

func deserialize_vector_SyncEffect<D: Deserializer>(deserializer: D) throws -> [PersonaCoreWire.SyncEffect] {
    let length = try deserializer.deserialize_len()
    var obj : [PersonaCoreWire.SyncEffect] = []
    for _ in 0..<length {
        obj.append(try PersonaCoreWire.SyncEffect.deserialize(deserializer: deserializer))
    }
    return obj
}

func serialize_vector_SyncTimer<S: Serializer>(value: [PersonaCoreWire.SyncTimer], serializer: S) throws {
    try serializer.serialize_len(value: value.count)
    for item in value {
        try item.serialize(serializer: serializer)
    }
}

func deserialize_vector_SyncTimer<D: Deserializer>(deserializer: D) throws -> [PersonaCoreWire.SyncTimer] {
    let length = try deserializer.deserialize_len()
    var obj : [PersonaCoreWire.SyncTimer] = []
    for _ in 0..<length {
        obj.append(try PersonaCoreWire.SyncTimer.deserialize(deserializer: deserializer))
    }
    return obj
}

func serialize_vector_array2_str_array<S: Serializer>(value: [[String]], serializer: S) throws {
    try serializer.serialize_len(value: value.count)
    for item in value {
        try serialize_array2_str_array(value: item, serializer: serializer)
    }
}

func deserialize_vector_array2_str_array<D: Deserializer>(deserializer: D) throws -> [[String]] {
    let length = try deserializer.deserialize_len()
    var obj : [[String]] = []
    for _ in 0..<length {
        obj.append(try deserialize_array2_str_array(deserializer: deserializer))
    }
    return obj
}
