package persona.core.rustcore.wire


sealed class Action {
    @Throws(com.novi.serde.SerializationError::class)
    abstract fun serialize(serializer: com.novi.serde.Serializer)

    companion object {
        @Throws(com.novi.serde.DeserializationError::class)
        fun deserialize(deserializer: com.novi.serde.Deserializer): Action {
            val index = deserializer.deserialize_variant_index()
            return when (index) {
                0 -> OpenChat.load(deserializer)
                1 -> CloseChat.load(deserializer)
                2 -> Chat.load(deserializer)
                3 -> WirePayload.load(deserializer)
                4 -> ContinueFill.load(deserializer)
                5 -> HubChanged.load(deserializer)
                6 -> Ack.load(deserializer)
                7 -> AddScope.load(deserializer)
                8 -> RemoveScope.load(deserializer)
                9 -> OpenChatStored.load(deserializer)
                10 -> SaveLaunch.load(deserializer)
                11 -> RestoreLaunch.load(deserializer)
                12 -> Tick.load(deserializer)
                13 -> FlushStorage.load(deserializer)
                else -> throw com.novi.serde.DeserializationError("Unknown variant index for Action: " + index)
            }
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun bincodeDeserialize(input: ByteArray): Action {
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

    data class OpenChat(
        val chat: String,
        val snapshot: persona.core.rustcore.wire.ChatSnapshot
    ) : Action() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(0)
            serializer.serialize_str(this.chat)
            this.snapshot.serialize(serializer)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): OpenChat {
                deserializer.increase_container_depth()
                val chat = deserializer.deserialize_str()
                val snapshot = persona.core.rustcore.wire.ChatSnapshot.deserialize(deserializer)
                deserializer.decrease_container_depth()
                return OpenChat(chat, snapshot)
            }
        }
    }

    data class CloseChat(
        val chat: String
    ) : Action() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(1)
            serializer.serialize_str(this.chat)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): CloseChat {
                deserializer.increase_container_depth()
                val chat = deserializer.deserialize_str()
                deserializer.decrease_container_depth()
                return CloseChat(chat)
            }
        }
    }

    data class Chat(
        val chat: String,
        val event: persona.core.rustcore.wire.ChatEvent
    ) : Action() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(2)
            serializer.serialize_str(this.chat)
            this.event.serialize(serializer)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): Chat {
                deserializer.increase_container_depth()
                val chat = deserializer.deserialize_str()
                val event = persona.core.rustcore.wire.ChatEvent.deserialize(deserializer)
                deserializer.decrease_container_depth()
                return Chat(chat, event)
            }
        }
    }

    data class WirePayload(
        val chat: String,
        val payload: persona.core.rustcore.wire.Payload
    ) : Action() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(3)
            serializer.serialize_str(this.chat)
            this.payload.serialize(serializer)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): WirePayload {
                deserializer.increase_container_depth()
                val chat = deserializer.deserialize_str()
                val payload = persona.core.rustcore.wire.Payload.deserialize(deserializer)
                deserializer.decrease_container_depth()
                return WirePayload(chat, payload)
            }
        }
    }

    data class ContinueFill(
        val chat: String
    ) : Action() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(4)
            serializer.serialize_str(this.chat)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): ContinueFill {
                deserializer.increase_container_depth()
                val chat = deserializer.deserialize_str()
                deserializer.decrease_container_depth()
                return ContinueFill(chat)
            }
        }
    }

    data class HubChanged(
        val chat: String
    ) : Action() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(5)
            serializer.serialize_str(this.chat)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): HubChanged {
                deserializer.increase_container_depth()
                val chat = deserializer.deserialize_str()
                deserializer.decrease_container_depth()
                return HubChanged(chat)
            }
        }
    }

    data class Ack(
        val chat: String,
        val seq: ULong
    ) : Action() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(6)
            serializer.serialize_str(this.chat)
            serializer.serialize_u64(this.seq)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): Ack {
                deserializer.increase_container_depth()
                val chat = deserializer.deserialize_str()
                val seq = deserializer.deserialize_u64()
                deserializer.decrease_container_depth()
                return Ack(chat, seq)
            }
        }
    }

    data class AddScope(
        val id: String,
        val path: String
    ) : Action() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(7)
            serializer.serialize_str(this.id)
            serializer.serialize_str(this.path)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): AddScope {
                deserializer.increase_container_depth()
                val id = deserializer.deserialize_str()
                val path = deserializer.deserialize_str()
                deserializer.decrease_container_depth()
                return AddScope(id, path)
            }
        }
    }

    data class RemoveScope(
        val id: String
    ) : Action() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(8)
            serializer.serialize_str(this.id)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): RemoveScope {
                deserializer.increase_container_depth()
                val id = deserializer.deserialize_str()
                deserializer.decrease_container_depth()
                return RemoveScope(id)
            }
        }
    }

    data class OpenChatStored(
        val chat: String
    ) : Action() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(9)
            serializer.serialize_str(this.chat)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): OpenChatStored {
                deserializer.increase_container_depth()
                val chat = deserializer.deserialize_str()
                deserializer.decrease_container_depth()
                return OpenChatStored(chat)
            }
        }
    }

    data class SaveLaunch(
        val scope: String,
        val snapshot: persona.core.rustcore.wire.LaunchSnapshot
    ) : Action() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(10)
            serializer.serialize_str(this.scope)
            this.snapshot.serialize(serializer)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): SaveLaunch {
                deserializer.increase_container_depth()
                val scope = deserializer.deserialize_str()
                val snapshot = persona.core.rustcore.wire.LaunchSnapshot.deserialize(deserializer)
                deserializer.decrease_container_depth()
                return SaveLaunch(scope, snapshot)
            }
        }
    }

    data class RestoreLaunch(
        val scope: String
    ) : Action() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(11)
            serializer.serialize_str(this.scope)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): RestoreLaunch {
                deserializer.increase_container_depth()
                val scope = deserializer.deserialize_str()
                deserializer.decrease_container_depth()
                return RestoreLaunch(scope)
            }
        }
    }

    data class Tick(
        val now_unix: Long
    ) : Action() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(12)
            serializer.serialize_i64(this.now_unix)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): Tick {
                deserializer.increase_container_depth()
                val now_unix = deserializer.deserialize_i64()
                deserializer.decrease_container_depth()
                return Tick(now_unix)
            }
        }
    }

    object FlushStorage : Action() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(13)
            serializer.decrease_container_depth()
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun load(deserializer: com.novi.serde.Deserializer): FlushStorage {
            deserializer.increase_container_depth()
            deserializer.decrease_container_depth()
            return FlushStorage
        }
    }
}

