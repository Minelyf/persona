package persona.core.contracts

import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.boolean
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.put
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import kotlinx.serialization.json.int
import persona.core.contracts.api.AssistantConfig
import persona.core.contracts.api.AssistantConfigUpdate
import persona.core.contracts.api.AutoSupervisionMode
import persona.core.contracts.api.ConversationTagFilters
import persona.core.contracts.api.StandingMemoryBytes

class AssistantSetupTest {
    @Test fun recentTaskChatsIsOptionalAndWritesOnlyItself() {
        assertNull(JsonCodec.decodeFromJsonElement<AssistantConfig>(buildJsonObject { }).recentTaskChats)
        val read = JsonCodec.decodeFromJsonElement<AssistantConfig>(buildJsonObject { put("recent_task_chats", true) })
        assertEquals(true, read.recentTaskChats)
        val written = JsonCodec.encodeToJsonElement(AssistantConfigUpdate(recentTaskChats = true)).jsonObject
        assertEquals(setOf("recent_task_chats"), written.keys)
        assertEquals(true, written.getValue("recent_task_chats").jsonPrimitive.boolean)
    }

    @Test fun conversationOrderDistinguishesUnchangedResetAndSavedIds() {
        assertNull(JsonCodec.decodeFromJsonElement<AssistantConfig>(buildJsonObject { }).conversationOrder)
        val read = JsonCodec.decodeFromJsonElement<AssistantConfig>(
            JsonCodec.parseToJsonElement("""{"conversation_order":["b","unknown","a"]}"""),
        )
        assertEquals(listOf("b", "unknown", "a"), read.conversationOrder)
        assertTrue("null is omitted and leaves the setting unchanged",
            "conversation_order" !in JsonCodec.encodeToJsonElement(AssistantConfigUpdate()).jsonObject)
        val reset = JsonCodec.encodeToJsonElement(AssistantConfigUpdate(conversationOrder = emptyList())).jsonObject
        assertEquals(setOf("conversation_order"), reset.keys)
        assertEquals(emptyList<Nothing>(), reset.getValue("conversation_order").jsonArray)
        val written = JsonCodec.encodeToJsonElement(
            AssistantConfigUpdate(conversationOrder = listOf("b", "unknown", "a")),
        ).jsonObject.getValue("conversation_order").jsonArray
        assertEquals(listOf("b", "unknown", "a"), written.map { it.jsonPrimitive.content })
    }

    @Test fun conversationTagFiltersDistinguishAbsentNullEmptyAndOrderedArrays() {
        val absent = JsonCodec.decodeFromJsonElement<AssistantConfig>(buildJsonObject { }).conversationTagFilters
        assertFalse(absent.supported)
        assertNull(absent.entries)

        val automatic = JsonCodec.decodeFromJsonElement<AssistantConfig>(buildJsonObject {
            put("conversation_tag_filters", JsonNull)
        }).conversationTagFilters
        assertTrue(automatic.supported)
        assertNull(automatic.entries)

        val empty = JsonCodec.decodeFromJsonElement<AssistantConfig>(buildJsonObject {
            put("conversation_tag_filters", buildJsonArray { })
        }).conversationTagFilters
        assertEquals(ConversationTagFilters(emptyList()), empty)
        assertTrue(empty.customized)

        val ordered = JsonCodec.decodeFromJsonElement<AssistantConfig>(buildJsonObject {
            put("conversation_tag_filters", buildJsonArray {
                add(kotlinx.serialization.json.JsonPrimitive("second"))
                add(kotlinx.serialization.json.JsonPrimitive("first"))
            })
        }).conversationTagFilters
        assertEquals(listOf("second", "first"), ordered.entries)
    }

    @Test fun conversationTagFilterUpdatesWriteExactNullEmptyAndOrderedBodies() {
        assertFalse(JsonCodec.encodeToJsonElement(AssistantConfigUpdate()).jsonObject
            .containsKey("conversation_tag_filters"))
        assertEquals(JsonNull, JsonCodec.encodeToJsonElement(AssistantConfigUpdate(
            conversationTagFilters = ConversationTagFilters(null),
        )).jsonObject.getValue("conversation_tag_filters"))
        assertEquals("""{"conversation_tag_filters":[]}""", JsonCodec.encodeToString(
            AssistantConfigUpdate(conversationTagFilters = ConversationTagFilters(emptyList())),
        ))
        assertEquals("""{"conversation_tag_filters":["second","first"]}""", JsonCodec.encodeToString(
            AssistantConfigUpdate(conversationTagFilters = ConversationTagFilters(listOf("second", "first"))),
        ))
    }

    @Test fun autoSupervisionModeDecodesAllOutcomesOffUnknownLegacyAndAbsent() {
        val older = JsonCodec.decodeFromJsonElement<AssistantConfig>(buildJsonObject { })
        assertNull(older.autoSupervisionMode)
        assertNull(older.autoSupervisionMessages)
        assertNull(older.effectiveSupervisionMode)
        assertFalse(older.supportsSupervisionOutcomes)

        val legacyOn = JsonCodec.decodeFromJsonElement<AssistantConfig>(buildJsonObject {
            put("auto_supervision_messages", true)
        })
        assertNull(legacyOn.autoSupervisionMode)
        assertEquals(true, legacyOn.autoSupervisionMessages)
        assertEquals(AutoSupervisionMode.All, legacyOn.effectiveSupervisionMode)
        assertFalse(legacyOn.supportsSupervisionOutcomes)
        assertEquals(AutoSupervisionMode.LEGACY_MODES, legacyOn.supervisionModeChoices)

        val legacyOff = JsonCodec.decodeFromJsonElement<AssistantConfig>(buildJsonObject {
            put("auto_supervision_messages", false)
        })
        assertEquals(AutoSupervisionMode.Off, legacyOff.effectiveSupervisionMode)

        for ((wire, expected) in listOf(
            "all" to AutoSupervisionMode.All,
            "outcomes" to AutoSupervisionMode.Outcomes,
            "off" to AutoSupervisionMode.Off,
            "digest_only" to AutoSupervisionMode.Unknown("digest_only"),
        )) {
            val read = JsonCodec.decodeFromJsonElement<AssistantConfig>(buildJsonObject {
                put("auto_supervision_mode", wire)
                put("auto_supervision_messages", wire != "off")
            })
            assertEquals(expected, read.autoSupervisionMode)
            assertEquals(expected, read.effectiveSupervisionMode)
            assertTrue(read.supportsSupervisionOutcomes)
            assertEquals(AutoSupervisionMode.ALL_MODES, read.supervisionModeChoices)
        }

        val blankFallsBack = JsonCodec.decodeFromJsonElement<AssistantConfig>(buildJsonObject {
            put("auto_supervision_mode", "")
            put("auto_supervision_messages", false)
        })
        assertEquals(AutoSupervisionMode.Off, blankFallsBack.effectiveSupervisionMode)
        assertFalse(blankFallsBack.supportsSupervisionOutcomes)

        val modeUpdate = JsonCodec.encodeToJsonElement(
            AssistantConfigUpdate(autoSupervisionMode = AutoSupervisionMode.Outcomes),
        ).jsonObject
        assertEquals(setOf("auto_supervision_mode"), modeUpdate.keys)
        assertEquals("outcomes", modeUpdate.getValue("auto_supervision_mode").jsonPrimitive.content)

        val legacyUpdate = JsonCodec.encodeToJsonElement(
            AssistantConfigUpdate(autoSupervisionMessages = false),
        ).jsonObject
        assertEquals(setOf("auto_supervision_messages"), legacyUpdate.keys)
        assertEquals(false, legacyUpdate.getValue("auto_supervision_messages").jsonPrimitive.boolean)

        val emptyUpdate = JsonCodec.encodeToJsonElement(AssistantConfigUpdate()).jsonObject
        assertFalse("auto_supervision_mode" in emptyUpdate)
        assertFalse("auto_supervision_messages" in emptyUpdate)
    }

    @Test fun standingMemoryBytesDecodesKnownUnknownAbsentAndWritesExactBytes() {
        val older = JsonCodec.decodeFromJsonElement<AssistantConfig>(buildJsonObject { })
        assertNull(older.memoryExtensionStandingBytes)

        for ((wire, expected) in listOf(
            4096 to StandingMemoryBytes.Kb4,
            8192 to StandingMemoryBytes.Kb8,
            16384 to StandingMemoryBytes.Kb16,
            32768 to StandingMemoryBytes.Unknown(32768),
        )) {
            val read = JsonCodec.decodeFromJsonElement<AssistantConfig>(buildJsonObject {
                put("memory_extension_standing_bytes", wire)
            })
            assertEquals(expected, read.memoryExtensionStandingBytes)
            assertEquals(wire, read.memoryExtensionStandingBytes?.bytes)
        }

        val update = JsonCodec.encodeToJsonElement(
            AssistantConfigUpdate(memoryExtensionStandingBytes = StandingMemoryBytes.Kb8),
        ).jsonObject
        assertEquals(setOf("memory_extension_standing_bytes"), update.keys)
        assertEquals(8192, update.getValue("memory_extension_standing_bytes").jsonPrimitive.int)

        val emptyUpdate = JsonCodec.encodeToJsonElement(AssistantConfigUpdate()).jsonObject
        assertFalse("memory_extension_standing_bytes" in emptyUpdate)
    }

    @Test fun memoryDreamingDecodesBooleanOrAbsentAndWritesSparseUpdate() {
        val older = JsonCodec.decodeFromJsonElement<AssistantConfig>(buildJsonObject { })
        assertNull(older.memoryDreaming)
        val explicitNull = JsonCodec.decodeFromJsonElement<AssistantConfig>(buildJsonObject {
            put("memory_dreaming", kotlinx.serialization.json.JsonNull)
        })
        assertNull(explicitNull.memoryDreaming)

        for (value in listOf(false, true)) {
            val read = JsonCodec.decodeFromJsonElement<AssistantConfig>(buildJsonObject {
                put("memory_dreaming", value)
            })
            assertEquals(value, read.memoryDreaming)

            val update = JsonCodec.encodeToJsonElement(AssistantConfigUpdate(memoryDreaming = value)).jsonObject
            assertEquals(setOf("memory_dreaming"), update.keys)
            assertEquals(value, update.getValue("memory_dreaming").jsonPrimitive.boolean)
        }

        val emptyUpdate = JsonCodec.encodeToJsonElement(AssistantConfigUpdate()).jsonObject
        assertFalse("memory_dreaming" in emptyUpdate)
    }
}
