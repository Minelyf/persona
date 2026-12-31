package persona.core.rustcore.wire


sealed class SyncEffect {
    @Throws(com.novi.serde.SerializationError::class)
    abstract fun serialize(serializer: com.novi.serde.Serializer)

    companion object {
        @Throws(com.novi.serde.DeserializationError::class)
        fun deserialize(deserializer: com.novi.serde.Deserializer): SyncEffect {
            val index = deserializer.deserialize_variant_index()
            return when (index) {
                0 -> OpenSocket.load(deserializer)
                1 -> CloseSocket.load(deserializer)
                2 -> SendWs.load(deserializer)
                3 -> DidConnect.load(deserializer)
                4 -> Ping.load(deserializer)
                5 -> Schedule.load(deserializer)
                6 -> CancelTimer.load(deserializer)
                7 -> ShowPhase.load(deserializer)
                else -> throw com.novi.serde.DeserializationError("Unknown variant index for SyncEffect: " + index)
            }
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun bincodeDeserialize(input: ByteArray): SyncEffect {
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

    data class OpenSocket(
        val generation: ULong,
        val config: persona.core.rustcore.wire.SyncConfig,
        val query: kotlin.collections.List<kotlin.collections.List<String>>
    ) : SyncEffect() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(0)
            serializer.serialize_u64(this.generation)
            this.config.serialize(serializer)
            TraitHelpers.serialize_vector_array2_str_array(this.query, serializer)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): OpenSocket {
                deserializer.increase_container_depth()
                val generation = deserializer.deserialize_u64()
                val config = persona.core.rustcore.wire.SyncConfig.deserialize(deserializer)
                val query = TraitHelpers.deserialize_vector_array2_str_array(deserializer)
                deserializer.decrease_container_depth()
                return OpenSocket(generation, config, query)
            }
        }
    }

    data class CloseSocket(
        val generation: ULong,
        val code: UShort
    ) : SyncEffect() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(1)
            serializer.serialize_u64(this.generation)
            serializer.serialize_u16(this.code)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): CloseSocket {
                deserializer.increase_container_depth()
                val generation = deserializer.deserialize_u64()
                val code = deserializer.deserialize_u16()
                deserializer.decrease_container_depth()
                return CloseSocket(generation, code)
            }
        }
    }

    data class SendWs(
        val generation: ULong,
        val message: persona.core.rustcore.wire.SyncMessage
    ) : SyncEffect() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(2)
            serializer.serialize_u64(this.generation)
            this.message.serialize(serializer)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): SendWs {
                deserializer.increase_container_depth()
                val generation = deserializer.deserialize_u64()
                val message = persona.core.rustcore.wire.SyncMessage.deserialize(deserializer)
                deserializer.decrease_container_depth()
                return SendWs(generation, message)
            }
        }
    }

    data class DidConnect(
        val generation: ULong,
        val refetch: Boolean
    ) : SyncEffect() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(3)
            serializer.serialize_u64(this.generation)
            serializer.serialize_bool(this.refetch)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): DidConnect {
                deserializer.increase_container_depth()
                val generation = deserializer.deserialize_u64()
                val refetch = deserializer.deserialize_bool()
                deserializer.decrease_container_depth()
                return DidConnect(generation, refetch)
            }
        }
    }

    data class Ping(
        val generation: ULong
    ) : SyncEffect() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(4)
            serializer.serialize_u64(this.generation)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): Ping {
                deserializer.increase_container_depth()
                val generation = deserializer.deserialize_u64()
                deserializer.decrease_container_depth()
                return Ping(generation)
            }
        }
    }

    data class Schedule(
        val timer: persona.core.rustcore.wire.SyncTimer
    ) : SyncEffect() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(5)
            this.timer.serialize(serializer)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): Schedule {
                deserializer.increase_container_depth()
                val timer = persona.core.rustcore.wire.SyncTimer.deserialize(deserializer)
                deserializer.decrease_container_depth()
                return Schedule(timer)
            }
        }
    }

    data class CancelTimer(
        val timer: persona.core.rustcore.wire.SyncTimer
    ) : SyncEffect() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(6)
            this.timer.serialize(serializer)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): CancelTimer {
                deserializer.increase_container_depth()
                val timer = persona.core.rustcore.wire.SyncTimer.deserialize(deserializer)
                deserializer.decrease_container_depth()
                return CancelTimer(timer)
            }
        }
    }

    data class ShowPhase(
        val phase: persona.core.rustcore.wire.SyncPhase
    ) : SyncEffect() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(7)
            this.phase.serialize(serializer)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): ShowPhase {
                deserializer.increase_container_depth()
                val phase = persona.core.rustcore.wire.SyncPhase.deserialize(deserializer)
                deserializer.decrease_container_depth()
                return ShowPhase(phase)
            }
        }
    }
}
