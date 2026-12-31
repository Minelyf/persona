package persona.core.rustcore.wire


data class SyncState(
    val config: persona.core.rustcore.wire.SyncConfig?,
    val socket: persona.core.rustcore.wire.SyncSocket,
    val generation: ULong,
    val cursor: persona.core.rustcore.wire.SyncCursor?,
    val resumed: Boolean,
    val stalled: Boolean,
    val rejected: Boolean,
    val restart_notice: Boolean,
    val backoff_ms: ULong,
    val drop: persona.core.rustcore.wire.SyncDrop?,
    val background: Boolean,
    val suspended: Boolean,
    val network_up: Boolean,
    val shown: persona.core.rustcore.wire.SyncPhase,
    val timer_serial: ULong,
    val timers: kotlin.collections.List<persona.core.rustcore.wire.SyncTimer>
) {

    @Throws(com.novi.serde.SerializationError::class)
    fun serialize(serializer: com.novi.serde.Serializer) {
        serializer.increase_container_depth()
        TraitHelpers.serialize_option_SyncConfig(this.config, serializer)
        this.socket.serialize(serializer)
        serializer.serialize_u64(this.generation)
        TraitHelpers.serialize_option_SyncCursor(this.cursor, serializer)
        serializer.serialize_bool(this.resumed)
        serializer.serialize_bool(this.stalled)
        serializer.serialize_bool(this.rejected)
        serializer.serialize_bool(this.restart_notice)
        serializer.serialize_u64(this.backoff_ms)
        TraitHelpers.serialize_option_SyncDrop(this.drop, serializer)
        serializer.serialize_bool(this.background)
        serializer.serialize_bool(this.suspended)
        serializer.serialize_bool(this.network_up)
        this.shown.serialize(serializer)
        serializer.serialize_u64(this.timer_serial)
        TraitHelpers.serialize_vector_SyncTimer(this.timers, serializer)
        serializer.decrease_container_depth()
    }

    @Throws(com.novi.serde.SerializationError::class)
    fun bincodeSerialize(): ByteArray {
        val serializer = com.novi.bincode.BincodeSerializer()
        serialize(serializer)
        return serializer.get_bytes()
    }

    companion object {
        @Throws(com.novi.serde.DeserializationError::class)
        fun deserialize(deserializer: com.novi.serde.Deserializer): SyncState {
            deserializer.increase_container_depth()
            val config = TraitHelpers.deserialize_option_SyncConfig(deserializer)
            val socket = persona.core.rustcore.wire.SyncSocket.deserialize(deserializer)
            val generation = deserializer.deserialize_u64()
            val cursor = TraitHelpers.deserialize_option_SyncCursor(deserializer)
            val resumed = deserializer.deserialize_bool()
            val stalled = deserializer.deserialize_bool()
            val rejected = deserializer.deserialize_bool()
            val restart_notice = deserializer.deserialize_bool()
            val backoff_ms = deserializer.deserialize_u64()
            val drop = TraitHelpers.deserialize_option_SyncDrop(deserializer)
            val background = deserializer.deserialize_bool()
            val suspended = deserializer.deserialize_bool()
            val network_up = deserializer.deserialize_bool()
            val shown = persona.core.rustcore.wire.SyncPhase.deserialize(deserializer)
            val timer_serial = deserializer.deserialize_u64()
            val timers = TraitHelpers.deserialize_vector_SyncTimer(deserializer)
            deserializer.decrease_container_depth()
            return SyncState(config, socket, generation, cursor, resumed, stalled, rejected, restart_notice, backoff_ms, drop, background, suspended, network_up, shown, timer_serial, timers)
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun bincodeDeserialize(input: ByteArray): SyncState {
            val deserializer = com.novi.bincode.BincodeDeserializer(input)
            val value = deserialize(deserializer)
            if (deserializer.get_buffer_offset() < input.size) {
                throw com.novi.serde.DeserializationError("Some input bytes were not read")
            }
            return value
        }
    }
}
