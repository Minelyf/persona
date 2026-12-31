package persona.core.rustcore.wire


data class LaunchSnapshot(
    val machines_json: String,
    val sessions_json: String,
    val interactions_json: String,
    val assistant_json: String?,
    val managers_json: String?,
    val default_manager: String?,
    val picked_json: String?,
    val picked_manager: String?,
    val saved_at_unix: Long
) {

    @Throws(com.novi.serde.SerializationError::class)
    fun serialize(serializer: com.novi.serde.Serializer) {
        serializer.increase_container_depth()
        serializer.serialize_str(this.machines_json)
        serializer.serialize_str(this.sessions_json)
        serializer.serialize_str(this.interactions_json)
        TraitHelpers.serialize_option_str(this.assistant_json, serializer)
        TraitHelpers.serialize_option_str(this.managers_json, serializer)
        TraitHelpers.serialize_option_str(this.default_manager, serializer)
        TraitHelpers.serialize_option_str(this.picked_json, serializer)
        TraitHelpers.serialize_option_str(this.picked_manager, serializer)
        serializer.serialize_i64(this.saved_at_unix)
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
        fun deserialize(deserializer: com.novi.serde.Deserializer): LaunchSnapshot {
            deserializer.increase_container_depth()
            val machines_json = deserializer.deserialize_str()
            val sessions_json = deserializer.deserialize_str()
            val interactions_json = deserializer.deserialize_str()
            val assistant_json = TraitHelpers.deserialize_option_str(deserializer)
            val managers_json = TraitHelpers.deserialize_option_str(deserializer)
            val default_manager = TraitHelpers.deserialize_option_str(deserializer)
            val picked_json = TraitHelpers.deserialize_option_str(deserializer)
            val picked_manager = TraitHelpers.deserialize_option_str(deserializer)
            val saved_at_unix = deserializer.deserialize_i64()
            deserializer.decrease_container_depth()
            return LaunchSnapshot(machines_json, sessions_json, interactions_json, assistant_json, managers_json, default_manager, picked_json, picked_manager, saved_at_unix)
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun bincodeDeserialize(input: ByteArray): LaunchSnapshot {
            val deserializer = com.novi.bincode.BincodeDeserializer(input)
            val value = deserialize(deserializer)
            if (deserializer.get_buffer_offset() < input.size) {
                throw com.novi.serde.DeserializationError("Some input bytes were not read")
            }
            return value
        }
    }
}
