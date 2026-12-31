package persona.core.rustcore.wire


sealed class SyncMessage {
    @Throws(com.novi.serde.SerializationError::class)
    abstract fun serialize(serializer: com.novi.serde.Serializer)

    companion object {
        @Throws(com.novi.serde.DeserializationError::class)
        fun deserialize(deserializer: com.novi.serde.Deserializer): SyncMessage {
            val index = deserializer.deserialize_variant_index()
            return when (index) {
                0 -> ClientHello.load(deserializer)
                else -> throw com.novi.serde.DeserializationError("Unknown variant index for SyncMessage: " + index)
            }
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun bincodeDeserialize(input: ByteArray): SyncMessage {
            val deserializer = com.novi.bincode.BincodeDeserializer(input)
            val value = deserialize(deserializer)
            if (deserializer.get_buffer_offset() < input.size) {
                throw com.novi.serde.DeserializationError("Some input bytes were not read")
            }
            return value
        }
    }

    @Throws(com.novi.serde.SerializationError::class)
    fun bincodeSerialize(): ByteArray {
        val serializer = com.novi.bincode.BincodeSerializer()
        serialize(serializer)
        return serializer.get_bytes()
    }

    object ClientHello : SyncMessage() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(0)
            serializer.decrease_container_depth()
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun load(deserializer: com.novi.serde.Deserializer): ClientHello {
            deserializer.increase_container_depth()
            deserializer.decrease_container_depth()
            return ClientHello
        }
    }
}
