package persona.core.rustcore.wire

object TraitHelpers {
    @Throws(com.novi.serde.SerializationError::class)
    fun serialize_array2_str_array(value: kotlin.collections.List<String>, serializer: com.novi.serde.Serializer) {
        if (value.size != 2) {
            throw IllegalArgumentException("Invalid length for fixed-size array: " + value.size + " instead of " + 2)
        }
        for (item in value) {
            serializer.serialize_str(item)
        }
    }

    @Throws(com.novi.serde.DeserializationError::class)
    fun deserialize_array2_str_array(deserializer: com.novi.serde.Deserializer): kotlin.collections.List<String> {
        val obj = ArrayList<String>(2)
        for (i in 0 until 2) {
            obj.add(deserializer.deserialize_str())
        }
        return obj
    }

    @Throws(com.novi.serde.SerializationError::class)
    fun serialize_option_LaunchSnapshot(value: persona.core.rustcore.wire.LaunchSnapshot?, serializer: com.novi.serde.Serializer) {
        if (value == null) {
            serializer.serialize_option_tag(false)
        } else {
            serializer.serialize_option_tag(true)
            value.serialize(serializer)
        }
    }

    @Throws(com.novi.serde.DeserializationError::class)
    fun deserialize_option_LaunchSnapshot(deserializer: com.novi.serde.Deserializer): persona.core.rustcore.wire.LaunchSnapshot? {
        val tag = deserializer.deserialize_option_tag()
        return if (!tag) {
            null
        } else {
            persona.core.rustcore.wire.LaunchSnapshot.deserialize(deserializer)
        }
    }

    @Throws(com.novi.serde.SerializationError::class)
    fun serialize_option_SyncConfig(value: persona.core.rustcore.wire.SyncConfig?, serializer: com.novi.serde.Serializer) {
        if (value == null) {
            serializer.serialize_option_tag(false)
        } else {
            serializer.serialize_option_tag(true)
            value.serialize(serializer)
        }
    }

    @Throws(com.novi.serde.DeserializationError::class)
    fun deserialize_option_SyncConfig(deserializer: com.novi.serde.Deserializer): persona.core.rustcore.wire.SyncConfig? {
        val tag = deserializer.deserialize_option_tag()
        return if (!tag) {
            null
        } else {
            persona.core.rustcore.wire.SyncConfig.deserialize(deserializer)
        }
    }

    @Throws(com.novi.serde.SerializationError::class)
    fun serialize_option_SyncCursor(value: persona.core.rustcore.wire.SyncCursor?, serializer: com.novi.serde.Serializer) {
        if (value == null) {
            serializer.serialize_option_tag(false)
        } else {
            serializer.serialize_option_tag(true)
            value.serialize(serializer)
        }
    }

    @Throws(com.novi.serde.DeserializationError::class)
    fun deserialize_option_SyncCursor(deserializer: com.novi.serde.Deserializer): persona.core.rustcore.wire.SyncCursor? {
        val tag = deserializer.deserialize_option_tag()
        return if (!tag) {
            null
        } else {
            persona.core.rustcore.wire.SyncCursor.deserialize(deserializer)
        }
    }

    @Throws(com.novi.serde.SerializationError::class)
    fun serialize_option_SyncDrop(value: persona.core.rustcore.wire.SyncDrop?, serializer: com.novi.serde.Serializer) {
        if (value == null) {
            serializer.serialize_option_tag(false)
        } else {
            serializer.serialize_option_tag(true)
            value.serialize(serializer)
        }
    }

    @Throws(com.novi.serde.DeserializationError::class)
    fun deserialize_option_SyncDrop(deserializer: com.novi.serde.Deserializer): persona.core.rustcore.wire.SyncDrop? {
        val tag = deserializer.deserialize_option_tag()
        return if (!tag) {
            null
        } else {
            persona.core.rustcore.wire.SyncDrop.deserialize(deserializer)
        }
    }

    @Throws(com.novi.serde.SerializationError::class)
    fun serialize_option_SyncState(value: persona.core.rustcore.wire.SyncState?, serializer: com.novi.serde.Serializer) {
        if (value == null) {
            serializer.serialize_option_tag(false)
        } else {
            serializer.serialize_option_tag(true)
            value.serialize(serializer)
        }
    }

    @Throws(com.novi.serde.DeserializationError::class)
    fun deserialize_option_SyncState(deserializer: com.novi.serde.Deserializer): persona.core.rustcore.wire.SyncState? {
        val tag = deserializer.deserialize_option_tag()
        return if (!tag) {
            null
        } else {
            persona.core.rustcore.wire.SyncState.deserialize(deserializer)
        }
    }

    @Throws(com.novi.serde.SerializationError::class)
    fun serialize_option_bool(value: Boolean?, serializer: com.novi.serde.Serializer) {
        if (value == null) {
            serializer.serialize_option_tag(false)
        } else {
            serializer.serialize_option_tag(true)
            serializer.serialize_bool(value)
        }
    }

    @Throws(com.novi.serde.DeserializationError::class)
    fun deserialize_option_bool(deserializer: com.novi.serde.Deserializer): Boolean? {
        val tag = deserializer.deserialize_option_tag()
        return if (!tag) {
            null
        } else {
            deserializer.deserialize_bool()
        }
    }

    @Throws(com.novi.serde.SerializationError::class)
    fun serialize_option_i64(value: Long?, serializer: com.novi.serde.Serializer) {
        if (value == null) {
            serializer.serialize_option_tag(false)
        } else {
            serializer.serialize_option_tag(true)
            serializer.serialize_i64(value)
        }
    }

    @Throws(com.novi.serde.DeserializationError::class)
    fun deserialize_option_i64(deserializer: com.novi.serde.Deserializer): Long? {
        val tag = deserializer.deserialize_option_tag()
        return if (!tag) {
            null
        } else {
            deserializer.deserialize_i64()
        }
    }

    @Throws(com.novi.serde.SerializationError::class)
    fun serialize_option_str(value: String?, serializer: com.novi.serde.Serializer) {
        if (value == null) {
            serializer.serialize_option_tag(false)
        } else {
            serializer.serialize_option_tag(true)
            serializer.serialize_str(value)
        }
    }

    @Throws(com.novi.serde.DeserializationError::class)
    fun deserialize_option_str(deserializer: com.novi.serde.Deserializer): String? {
        val tag = deserializer.deserialize_option_tag()
        return if (!tag) {
            null
        } else {
            deserializer.deserialize_str()
        }
    }

    @Throws(com.novi.serde.SerializationError::class)
    fun serialize_option_u16(value: UShort?, serializer: com.novi.serde.Serializer) {
        if (value == null) {
            serializer.serialize_option_tag(false)
        } else {
            serializer.serialize_option_tag(true)
            serializer.serialize_u16(value)
        }
    }

    @Throws(com.novi.serde.DeserializationError::class)
    fun deserialize_option_u16(deserializer: com.novi.serde.Deserializer): UShort? {
        val tag = deserializer.deserialize_option_tag()
        return if (!tag) {
            null
        } else {
            deserializer.deserialize_u16()
        }
    }

    @Throws(com.novi.serde.SerializationError::class)
    fun serialize_option_u64(value: ULong?, serializer: com.novi.serde.Serializer) {
        if (value == null) {
            serializer.serialize_option_tag(false)
        } else {
            serializer.serialize_option_tag(true)
            serializer.serialize_u64(value)
        }
    }

    @Throws(com.novi.serde.DeserializationError::class)
    fun deserialize_option_u64(deserializer: com.novi.serde.Deserializer): ULong? {
        val tag = deserializer.deserialize_option_tag()
        return if (!tag) {
            null
        } else {
            deserializer.deserialize_u64()
        }
    }

    @Throws(com.novi.serde.SerializationError::class)
    fun serialize_vector_ListOp(value: kotlin.collections.List<persona.core.rustcore.wire.ListOp>, serializer: com.novi.serde.Serializer) {
        serializer.serialize_len(value.size.toLong())
        for (item in value) {
            item.serialize(serializer)
        }
    }

    @Throws(com.novi.serde.DeserializationError::class)
    fun deserialize_vector_ListOp(deserializer: com.novi.serde.Deserializer): kotlin.collections.List<persona.core.rustcore.wire.ListOp> {
        val length = deserializer.deserialize_len()
        val obj = ArrayList<persona.core.rustcore.wire.ListOp>(length.toInt())
        var i = 0L
        while (i < length) {
            obj.add(persona.core.rustcore.wire.ListOp.deserialize(deserializer))
            i += 1
        }
        return obj
    }

    @Throws(com.novi.serde.SerializationError::class)
    fun serialize_vector_StorageScope(value: kotlin.collections.List<persona.core.rustcore.wire.StorageScope>, serializer: com.novi.serde.Serializer) {
        serializer.serialize_len(value.size.toLong())
        for (item in value) {
            item.serialize(serializer)
        }
    }

    @Throws(com.novi.serde.DeserializationError::class)
    fun deserialize_vector_StorageScope(deserializer: com.novi.serde.Deserializer): kotlin.collections.List<persona.core.rustcore.wire.StorageScope> {
        val length = deserializer.deserialize_len()
        val obj = ArrayList<persona.core.rustcore.wire.StorageScope>(length.toInt())
        var i = 0L
        while (i < length) {
            obj.add(persona.core.rustcore.wire.StorageScope.deserialize(deserializer))
            i += 1
        }
        return obj
    }

    @Throws(com.novi.serde.SerializationError::class)
    fun serialize_vector_SyncEffect(value: kotlin.collections.List<persona.core.rustcore.wire.SyncEffect>, serializer: com.novi.serde.Serializer) {
        serializer.serialize_len(value.size.toLong())
        for (item in value) {
            item.serialize(serializer)
        }
    }

    @Throws(com.novi.serde.DeserializationError::class)
    fun deserialize_vector_SyncEffect(deserializer: com.novi.serde.Deserializer): kotlin.collections.List<persona.core.rustcore.wire.SyncEffect> {
        val length = deserializer.deserialize_len()
        val obj = ArrayList<persona.core.rustcore.wire.SyncEffect>(length.toInt())
        var i = 0L
        while (i < length) {
            obj.add(persona.core.rustcore.wire.SyncEffect.deserialize(deserializer))
            i += 1
        }
        return obj
    }

    @Throws(com.novi.serde.SerializationError::class)
    fun serialize_vector_SyncTimer(value: kotlin.collections.List<persona.core.rustcore.wire.SyncTimer>, serializer: com.novi.serde.Serializer) {
        serializer.serialize_len(value.size.toLong())
        for (item in value) {
            item.serialize(serializer)
        }
    }

    @Throws(com.novi.serde.DeserializationError::class)
    fun deserialize_vector_SyncTimer(deserializer: com.novi.serde.Deserializer): kotlin.collections.List<persona.core.rustcore.wire.SyncTimer> {
        val length = deserializer.deserialize_len()
        val obj = ArrayList<persona.core.rustcore.wire.SyncTimer>(length.toInt())
        var i = 0L
        while (i < length) {
            obj.add(persona.core.rustcore.wire.SyncTimer.deserialize(deserializer))
            i += 1
        }
        return obj
    }

    @Throws(com.novi.serde.SerializationError::class)
    fun serialize_vector_array2_str_array(value: kotlin.collections.List<kotlin.collections.List<String>>, serializer: com.novi.serde.Serializer) {
        serializer.serialize_len(value.size.toLong())
        for (item in value) {
            TraitHelpers.serialize_array2_str_array(item, serializer)
        }
    }

    @Throws(com.novi.serde.DeserializationError::class)
    fun deserialize_vector_array2_str_array(deserializer: com.novi.serde.Deserializer): kotlin.collections.List<kotlin.collections.List<String>> {
        val length = deserializer.deserialize_len()
        val obj = ArrayList<kotlin.collections.List<String>>(length.toInt())
        var i = 0L
        while (i < length) {
            obj.add(TraitHelpers.deserialize_array2_str_array(deserializer))
            i += 1
        }
        return obj
    }

}

