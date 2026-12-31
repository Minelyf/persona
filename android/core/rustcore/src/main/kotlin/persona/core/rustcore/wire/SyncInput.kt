package persona.core.rustcore.wire


sealed class SyncInput {
    @Throws(com.novi.serde.SerializationError::class)
    abstract fun serialize(serializer: com.novi.serde.Serializer)

    companion object {
        @Throws(com.novi.serde.DeserializationError::class)
        fun deserialize(deserializer: com.novi.serde.Deserializer): SyncInput {
            val index = deserializer.deserialize_variant_index()
            return when (index) {
                0 -> Connect.load(deserializer)
                1 -> RenewCredential.load(deserializer)
                2 -> Foreground.load(deserializer)
                3 -> Background.load(deserializer)
                4 -> WakePush.load(deserializer)
                5 -> EnsureConnected.load(deserializer)
                6 -> ReconnectNow.load(deserializer)
                7 -> NetworkPath.load(deserializer)
                8 -> Frame.load(deserializer)
                9 -> SocketHealth.load(deserializer)
                10 -> SocketFailed.load(deserializer)
                11 -> Tick.load(deserializer)
                else -> throw com.novi.serde.DeserializationError("Unknown variant index for SyncInput: " + index)
            }
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun bincodeDeserialize(input: ByteArray): SyncInput {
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

    data class Connect(
        val config: persona.core.rustcore.wire.SyncConfig
    ) : SyncInput() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(0)
            this.config.serialize(serializer)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): Connect {
                deserializer.increase_container_depth()
                val config = persona.core.rustcore.wire.SyncConfig.deserialize(deserializer)
                deserializer.decrease_container_depth()
                return Connect(config)
            }
        }
    }

    data class RenewCredential(
        val old: ULong,
        val new: ULong
    ) : SyncInput() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(1)
            serializer.serialize_u64(this.old)
            serializer.serialize_u64(this.new)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): RenewCredential {
                deserializer.increase_container_depth()
                val old = deserializer.deserialize_u64()
                val new = deserializer.deserialize_u64()
                deserializer.decrease_container_depth()
                return RenewCredential(old, new)
            }
        }
    }

    object Foreground : SyncInput() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(2)
            serializer.decrease_container_depth()
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun load(deserializer: com.novi.serde.Deserializer): Foreground {
            deserializer.increase_container_depth()
            deserializer.decrease_container_depth()
            return Foreground
        }
    }

    object Background : SyncInput() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(3)
            serializer.decrease_container_depth()
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun load(deserializer: com.novi.serde.Deserializer): Background {
            deserializer.increase_container_depth()
            deserializer.decrease_container_depth()
            return Background
        }
    }

    object WakePush : SyncInput() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(4)
            serializer.decrease_container_depth()
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun load(deserializer: com.novi.serde.Deserializer): WakePush {
            deserializer.increase_container_depth()
            deserializer.decrease_container_depth()
            return WakePush
        }
    }

    object EnsureConnected : SyncInput() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(5)
            serializer.decrease_container_depth()
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun load(deserializer: com.novi.serde.Deserializer): EnsureConnected {
            deserializer.increase_container_depth()
            deserializer.decrease_container_depth()
            return EnsureConnected
        }
    }

    object ReconnectNow : SyncInput() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(6)
            serializer.decrease_container_depth()
        }

        @Throws(com.novi.serde.DeserializationError::class)
        fun load(deserializer: com.novi.serde.Deserializer): ReconnectNow {
            deserializer.increase_container_depth()
            deserializer.decrease_container_depth()
            return ReconnectNow
        }
    }

    data class NetworkPath(
        val up: Boolean
    ) : SyncInput() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(7)
            serializer.serialize_bool(this.up)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): NetworkPath {
                deserializer.increase_container_depth()
                val up = deserializer.deserialize_bool()
                deserializer.decrease_container_depth()
                return NetworkPath(up)
            }
        }
    }

    data class Frame(
        val generation: ULong,
        val meta: persona.core.rustcore.wire.SyncFrameMeta
    ) : SyncInput() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(8)
            serializer.serialize_u64(this.generation)
            this.meta.serialize(serializer)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): Frame {
                deserializer.increase_container_depth()
                val generation = deserializer.deserialize_u64()
                val meta = persona.core.rustcore.wire.SyncFrameMeta.deserialize(deserializer)
                deserializer.decrease_container_depth()
                return Frame(generation, meta)
            }
        }
    }

    data class SocketHealth(
        val generation: ULong,
        val stalled: Boolean
    ) : SyncInput() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(9)
            serializer.serialize_u64(this.generation)
            serializer.serialize_bool(this.stalled)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): SocketHealth {
                deserializer.increase_container_depth()
                val generation = deserializer.deserialize_u64()
                val stalled = deserializer.deserialize_bool()
                deserializer.decrease_container_depth()
                return SocketHealth(generation, stalled)
            }
        }
    }

    data class SocketFailed(
        val generation: ULong,
        val close_code: UShort?,
        val http_status: UShort?,
        val closed_quiet: Boolean,
        val jitter: Double
    ) : SyncInput() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(10)
            serializer.serialize_u64(this.generation)
            TraitHelpers.serialize_option_u16(this.close_code, serializer)
            TraitHelpers.serialize_option_u16(this.http_status, serializer)
            serializer.serialize_bool(this.closed_quiet)
            serializer.serialize_f64(this.jitter)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): SocketFailed {
                deserializer.increase_container_depth()
                val generation = deserializer.deserialize_u64()
                val close_code = TraitHelpers.deserialize_option_u16(deserializer)
                val http_status = TraitHelpers.deserialize_option_u16(deserializer)
                val closed_quiet = deserializer.deserialize_bool()
                val jitter = deserializer.deserialize_f64()
                deserializer.decrease_container_depth()
                return SocketFailed(generation, close_code, http_status, closed_quiet, jitter)
            }
        }
    }

    data class Tick(
        val timer: persona.core.rustcore.wire.SyncTimer
    ) : SyncInput() {

        @Throws(com.novi.serde.SerializationError::class)
        override fun serialize(serializer: com.novi.serde.Serializer) {
            serializer.increase_container_depth()
            serializer.serialize_variant_index(11)
            this.timer.serialize(serializer)
            serializer.decrease_container_depth()
        }

        companion object {
            @Throws(com.novi.serde.DeserializationError::class)
            fun load(deserializer: com.novi.serde.Deserializer): Tick {
                deserializer.increase_container_depth()
                val timer = persona.core.rustcore.wire.SyncTimer.deserialize(deserializer)
                deserializer.decrease_container_depth()
                return Tick(timer)
            }
        }
    }
}
