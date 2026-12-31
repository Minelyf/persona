package persona.core.rustcore.wire


data class SyncFrameMeta(
    val kind: persona.core.rustcore.wire.SyncFrameKind,
    val stream: String?,
    val seq: Long?,
    val resumed: Boolean
) {

    @Throws(com.novi.serde.SerializationError::class)
    fun serialize(serializer: com.novi.serde.Serializer) {
        serializer.increase_container_depth()
        this.kind.serialize(serializer)
        TraitHelpers.serialize_option_str(this.stream, serializer)
        TraitHelpers.serialize_option_i64(this.seq, serializer)
        serializer.serialize_bool(this.resumed)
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
        fun deserialize(deserializer: com.novi.serde.Deserializer): SyncFrameMeta {
            deserializer.increase_container_depth()
            val kind = persona.core.rustcore.wire.SyncFrameKind.deserialize(deserializer)
            val stream = TraitHelpers.deserialize_option_str(deserializer)
            val seq = TraitHelpers.deserialize_option_i64(deserializer)
            val resumed = deserializer.deserialize_bool()
            deserializer.decrease_container_depth()
            return SyncFrameMeta(kind, stream, seq, resumed)
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun bincodeDeserialize(input: ByteArray): SyncFrameMeta {
            val deserializer = com.novi.bincode.BincodeDeserializer(input)
            val value = deserialize(deserializer)
            if (deserializer.get_buffer_offset() < input.size) {
                throw com.novi.serde.DeserializationError("Some input bytes were not read")
            }
            return value
        }
    }
}
