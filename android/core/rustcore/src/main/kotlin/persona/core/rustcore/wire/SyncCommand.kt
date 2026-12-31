package persona.core.rustcore.wire


sealed class SyncCommand {
    @Throws(com.novi.serde.SerializationError::class)
    abstract fun serialize(serializer: com.novi.serde.Serializer)

    companion object {
        @Throws(com.novi.serde.DeserializationError::class)
        fun deserialize(deserializer: com.novi.serde.Deserializer): SyncCommand {
            val index = deserializer.deserialize_variant_index()
            return when (index) {
                0 -> Start.load(deserializer)
                1 -> Step.load(deserializer)
                else -> throw com.novi.serde.DeserializationError("Unknown variant index for SyncCommand: " + index)
            }
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun bincodeDeserialize(input: ByteArray): SyncCommand {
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

    data class Start(
        val features: String
    ) : SyncCommand() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(0)
            serializer.serialize_str(this.features)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): Start {
                deserializer.increase_container_depth()
                val features = deserializer.deserialize_str()
                deserializer.decrease_container_depth()
                return Start(features)
            }
        }
    }

    data class Step(
        val now: ULong,
        val input: persona.core.rustcore.wire.SyncInput,
        val inspect: Boolean
    ) : SyncCommand() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(1)
            serializer.serialize_u64(this.now)
            this.input.serialize(serializer)
            serializer.serialize_bool(this.inspect)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): Step {
                deserializer.increase_container_depth()
                val now = deserializer.deserialize_u64()
                val input = persona.core.rustcore.wire.SyncInput.deserialize(deserializer)
                val inspect = deserializer.deserialize_bool()
                deserializer.decrease_container_depth()
                return Step(now, input, inspect)
            }
        }
    }
}
