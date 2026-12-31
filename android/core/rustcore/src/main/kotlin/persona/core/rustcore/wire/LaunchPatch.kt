package persona.core.rustcore.wire


data class LaunchPatch(
    val version: ULong,
    val snapshot: persona.core.rustcore.wire.LaunchSnapshot?
) {

    @Throws(com.novi.serde.SerializationError::class)
    fun serialize(serializer: com.novi.serde.Serializer) {
        serializer.increase_container_depth()
        serializer.serialize_u64(this.version)
        TraitHelpers.serialize_option_LaunchSnapshot(this.snapshot, serializer)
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
        fun deserialize(deserializer: com.novi.serde.Deserializer): LaunchPatch {
            deserializer.increase_container_depth()
            val version = deserializer.deserialize_u64()
            val snapshot = TraitHelpers.deserialize_option_LaunchSnapshot(deserializer)
            deserializer.decrease_container_depth()
            return LaunchPatch(version, snapshot)
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun bincodeDeserialize(input: ByteArray): LaunchPatch {
            val deserializer = com.novi.bincode.BincodeDeserializer(input)
            val value = deserialize(deserializer)
            if (deserializer.get_buffer_offset() < input.size) {
                throw com.novi.serde.DeserializationError("Some input bytes were not read")
            }
            return value
        }
    }
}
