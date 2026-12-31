package persona.core.rustcore.wire


sealed class SyncFrameKind {
    @Throws(com.novi.serde.SerializationError::class)
    abstract fun serialize(serializer: com.novi.serde.Serializer)

    companion object {
        @Throws(com.novi.serde.DeserializationError::class)
        fun deserialize(deserializer: com.novi.serde.Deserializer): SyncFrameKind {
            val index = deserializer.deserialize_variant_index()
            return when (index) {
                0 -> Hello.load(deserializer)
                1 -> Broadcast.load(deserializer)
                2 -> Restarting.load(deserializer)
                3 -> PrivateExtension.load(deserializer)
                else -> throw com.novi.serde.DeserializationError("Unknown variant index for SyncFrameKind: " + index)
            }
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun bincodeDeserialize(input: ByteArray): SyncFrameKind {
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

    object Hello : SyncFrameKind() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(0)
            serializer.decrease_container_depth()
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun load(deserializer: com.novi.serde.Deserializer): Hello {
            deserializer.increase_container_depth()
            deserializer.decrease_container_depth()
            return Hello
        }
    }

    object Broadcast : SyncFrameKind() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(1)
            serializer.decrease_container_depth()
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun load(deserializer: com.novi.serde.Deserializer): Broadcast {
            deserializer.increase_container_depth()
            deserializer.decrease_container_depth()
            return Broadcast
        }
    }

    object Restarting : SyncFrameKind() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(2)
            serializer.decrease_container_depth()
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun load(deserializer: com.novi.serde.Deserializer): Restarting {
            deserializer.increase_container_depth()
            deserializer.decrease_container_depth()
            return Restarting
        }
    }

    object PrivateExtension : SyncFrameKind() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(3)
            serializer.decrease_container_depth()
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun load(deserializer: com.novi.serde.Deserializer): PrivateExtension {
            deserializer.increase_container_depth()
            deserializer.decrease_container_depth()
            return PrivateExtension
        }
    }
}
