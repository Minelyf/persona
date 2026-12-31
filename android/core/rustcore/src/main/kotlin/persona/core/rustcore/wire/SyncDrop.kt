package persona.core.rustcore.wire


data class SyncDrop(
    val origin: ULong,
    val since: ULong,
    val restart: Boolean,
    val fast_tries: UInt,
    val tries: UInt,
    val grace_over: Boolean
) {

    @Throws(com.novi.serde.SerializationError::class)
    fun serialize(serializer: com.novi.serde.Serializer) {
        serializer.increase_container_depth()
        serializer.serialize_u64(this.origin)
        serializer.serialize_u64(this.since)
        serializer.serialize_bool(this.restart)
        serializer.serialize_u32(this.fast_tries)
        serializer.serialize_u32(this.tries)
        serializer.serialize_bool(this.grace_over)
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
        fun deserialize(deserializer: com.novi.serde.Deserializer): SyncDrop {
            deserializer.increase_container_depth()
            val origin = deserializer.deserialize_u64()
            val since = deserializer.deserialize_u64()
            val restart = deserializer.deserialize_bool()
            val fast_tries = deserializer.deserialize_u32()
            val tries = deserializer.deserialize_u32()
            val grace_over = deserializer.deserialize_bool()
            deserializer.decrease_container_depth()
            return SyncDrop(origin, since, restart, fast_tries, tries, grace_over)
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun bincodeDeserialize(input: ByteArray): SyncDrop {
            val deserializer = com.novi.bincode.BincodeDeserializer(input)
            val value = deserialize(deserializer)
            if (deserializer.get_buffer_offset() < input.size) {
                throw com.novi.serde.DeserializationError("Some input bytes were not read")
            }
            return value
        }
    }
}
