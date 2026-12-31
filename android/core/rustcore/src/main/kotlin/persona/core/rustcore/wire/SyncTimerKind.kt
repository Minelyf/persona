package persona.core.rustcore.wire


sealed class SyncTimerKind {
    @Throws(com.novi.serde.SerializationError::class)
    abstract fun serialize(serializer: com.novi.serde.Serializer)

    companion object {
        @Throws(com.novi.serde.DeserializationError::class)
        fun deserialize(deserializer: com.novi.serde.Deserializer): SyncTimerKind {
            val index = deserializer.deserialize_variant_index()
            return when (index) {
                0 -> Reconnect.load(deserializer)
                1 -> Grace.load(deserializer)
                2 -> Phase.load(deserializer)
                3 -> Suspend.load(deserializer)
                else -> throw com.novi.serde.DeserializationError("Unknown variant index for SyncTimerKind: " + index)
            }
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun bincodeDeserialize(input: ByteArray): SyncTimerKind {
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

    object Reconnect : SyncTimerKind() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(0)
            serializer.decrease_container_depth()
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun load(deserializer: com.novi.serde.Deserializer): Reconnect {
            deserializer.increase_container_depth()
            deserializer.decrease_container_depth()
            return Reconnect
        }
    }

    object Grace : SyncTimerKind() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(1)
            serializer.decrease_container_depth()
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun load(deserializer: com.novi.serde.Deserializer): Grace {
            deserializer.increase_container_depth()
            deserializer.decrease_container_depth()
            return Grace
        }
    }

    object Phase : SyncTimerKind() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(2)
            serializer.decrease_container_depth()
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun load(deserializer: com.novi.serde.Deserializer): Phase {
            deserializer.increase_container_depth()
            deserializer.decrease_container_depth()
            return Phase
        }
    }

    object Suspend : SyncTimerKind() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(3)
            serializer.decrease_container_depth()
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun load(deserializer: com.novi.serde.Deserializer): Suspend {
            deserializer.increase_container_depth()
            deserializer.decrease_container_depth()
            return Suspend
        }
    }
}
