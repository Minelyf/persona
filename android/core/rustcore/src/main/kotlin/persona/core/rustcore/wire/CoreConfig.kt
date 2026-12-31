package persona.core.rustcore.wire


data class CoreConfig(
    val scopes: kotlin.collections.List<persona.core.rustcore.wire.StorageScope>
) {

    @Throws(com.novi.serde.SerializationError::class)
    fun serialize(serializer: com.novi.serde.Serializer) {
        serializer.increase_container_depth()
        TraitHelpers.serialize_vector_StorageScope(this.scopes, serializer)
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
        fun deserialize(deserializer: com.novi.serde.Deserializer): CoreConfig {
            deserializer.increase_container_depth()
            val scopes = TraitHelpers.deserialize_vector_StorageScope(deserializer)
            deserializer.decrease_container_depth()
            return CoreConfig(scopes)
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun bincodeDeserialize(input: ByteArray): CoreConfig {
            val deserializer = com.novi.bincode.BincodeDeserializer(input)
            val value = deserialize(deserializer)
            if (deserializer.get_buffer_offset() < input.size) {
                throw com.novi.serde.DeserializationError("Some input bytes were not read")
            }
            return value
        }
    }
}
