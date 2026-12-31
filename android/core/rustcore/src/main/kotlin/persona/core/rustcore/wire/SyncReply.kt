package persona.core.rustcore.wire


data class SyncReply(
    val state: persona.core.rustcore.wire.SyncState?,
    val actions: kotlin.collections.List<persona.core.rustcore.wire.SyncEffect>
) {

    @Throws(com.novi.serde.SerializationError::class)
    fun serialize(serializer: com.novi.serde.Serializer) {
        serializer.increase_container_depth()
        TraitHelpers.serialize_option_SyncState(this.state, serializer)
        TraitHelpers.serialize_vector_SyncEffect(this.actions, serializer)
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
        fun deserialize(deserializer: com.novi.serde.Deserializer): SyncReply {
            deserializer.increase_container_depth()
            val state = TraitHelpers.deserialize_option_SyncState(deserializer)
            val actions = TraitHelpers.deserialize_vector_SyncEffect(deserializer)
            deserializer.decrease_container_depth()
            return SyncReply(state, actions)
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun bincodeDeserialize(input: ByteArray): SyncReply {
            val deserializer = com.novi.bincode.BincodeDeserializer(input)
            val value = deserialize(deserializer)
            if (deserializer.get_buffer_offset() < input.size) {
                throw com.novi.serde.DeserializationError("Some input bytes were not read")
            }
            return value
        }
    }
}
