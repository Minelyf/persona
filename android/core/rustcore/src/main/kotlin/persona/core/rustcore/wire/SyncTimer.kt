package persona.core.rustcore.wire


data class SyncTimer(
    val kind: persona.core.rustcore.wire.SyncTimerKind,
    val id: ULong,
    val at: ULong
) {

    @Throws(com.novi.serde.SerializationError::class)
    fun serialize(serializer: com.novi.serde.Serializer) {
        serializer.increase_container_depth()
        this.kind.serialize(serializer)
        serializer.serialize_u64(this.id)
        serializer.serialize_u64(this.at)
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
        fun deserialize(deserializer: com.novi.serde.Deserializer): SyncTimer {
            deserializer.increase_container_depth()
            val kind = persona.core.rustcore.wire.SyncTimerKind.deserialize(deserializer)
            val id = deserializer.deserialize_u64()
            val at = deserializer.deserialize_u64()
            deserializer.decrease_container_depth()
            return SyncTimer(kind, id, at)
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun bincodeDeserialize(input: ByteArray): SyncTimer {
            val deserializer = com.novi.bincode.BincodeDeserializer(input)
            val value = deserialize(deserializer)
            if (deserializer.get_buffer_offset() < input.size) {
                throw com.novi.serde.DeserializationError("Some input bytes were not read")
            }
            return value
        }
    }
}
