package persona.core.rustcore

import java.io.File
import java.util.concurrent.ConcurrentLinkedQueue
import kotlinx.serialization.json.boolean
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import persona.core.domain.FixtureReader
import persona.core.rustcore.wire.Action
import persona.core.rustcore.wire.ChatEvent
import persona.core.rustcore.wire.Config
import persona.core.rustcore.wire.CoreConfig
import persona.core.rustcore.wire.Effect
import persona.core.rustcore.wire.LaunchSnapshot
import persona.core.rustcore.wire.ListOp
import persona.core.rustcore.wire.StorageScope
import persona.core.rustcore.wire.WireBatch

/** Host JNI with a real worker and files; no Room, Android context or native cache adapter. */
class StorageBindingTest {
    @get:Rule val temporary = TemporaryFolder()
    private val scope = "hub/generation"
    private val effects = ConcurrentLinkedQueue<Effect>()
    private val wakes = ConcurrentLinkedQueue<Long>()
    private val host = object : CoreHost {
        override fun changed(version: Long) { wakes.add(version) }
        override fun run(effect: Effect) { effects.add(effect) }
    }

    private fun RustCore.applyAll(vararg actions: Action) {
        actions.forEach { assertTrue(dispatch(it)) }
        assertTrue(flush(5000))
        assertTrue("unexpected effects: $effects", effects.isEmpty())
    }

    @Test fun launchRestoreUsesWorkerTicksAndBackgroundFlush() {
        val dir = temporary.newFolder()
        val snapshot = LaunchSnapshot("[]", "[ {\"session\":{\"id\":1,\"id\":2}} ]", "[]", "{}", null, "main", null, "picked", 10)
        RustCore(Config(), host).use { core ->
            core.applyAll(Action.AddScope(scope, dir.path), Action.RestoreLaunch(scope))
            val empty = core.drainLaunch(scope)
            assertEquals(null, empty.snapshot)
            assertEquals(empty.version.toLong(), wakes.remove())
            core.applyAll(Action.Tick(10), Action.SaveLaunch(scope, snapshot), Action.Tick(11))
            val file = File(dir, "snapshot.bin")
            assertFalse(file.exists())
            core.applyAll(Action.Tick(12))
            assertEquals("PCACHE01", file.readBytes().decodeToString(0, 8))
            core.applyAll(Action.Tick(14), Action.SaveLaunch(scope, snapshot.copy(assistant_json = null)), Action.FlushStorage)
            core.applyAll(Action.SaveLaunch(scope, snapshot), Action.RemoveScope(scope), Action.FlushStorage)
        }
        RustCore(CoreConfig(listOf(StorageScope(scope, dir.path))), host).use { core ->
            core.applyAll(Action.RestoreLaunch(scope))
            val hit = core.drainLaunch(scope)
            assertEquals(hit.version.toLong(), wakes.remove())
            assertEquals(snapshot.copy(assistant_json = null, saved_at_unix = 14), hit.snapshot)
            assertEquals(0L, core.drainLaunch(scope).version.toLong())
        }
    }

    @Test fun verifiedTailsRoundTripAcrossWorkersWithoutNormalizingItemBytes() {
        val config = CoreConfig(listOf(StorageScope(scope, temporary.newFolder().path)))
        val cases = FixtureReader.read("cache-window")
        assertEquals(7, cases.size)
        val duplicate = """{ "id":"first", "id":false, "seq":1, "kind":"text", "role":"assistant" }"""
        val expected = mutableMapOf<String, Pair<List<ListOp.Insert>, Boolean>>()
        RustCore(config, host).use { core ->
            fun save(name: String, items: String, kept: List<Pair<String, String>>, hasMore: Boolean) {
                val chat = "$scope|machine/$name"
                val batch = WireBatch(items, "revision", null, 12, null, true, false, false)
                core.applyAll(Action.OpenChatStored(chat), Action.Chat(chat, ChatEvent.Latest(batch)), Action.CloseChat(chat))
                expected[chat] = kept.mapIndexed { i, (id, raw) -> ListOp.Insert(i.toUInt(), id, raw) } to hasMore
            }
            for ((_, case) in cases) {
                val items = case.getValue("items").jsonArray
                val byID = items.associateBy { it.jsonObject.getValue("id").jsonPrimitive.content }
                val kept = case.getValue("expected_ids").jsonArray.map {
                    val id = it.jsonPrimitive.content
                    id to byID.getValue(id).toString()
                }
                save(case.getValue("name").jsonPrimitive.content, items.toString(), kept, case.getValue("has_more").jsonPrimitive.boolean)
            }
            save("duplicate", "[$duplicate]", listOf("first" to duplicate), false)
        }
        wakes.clear()
        RustCore(config, host).use { core ->
            for ((chat, result) in expected) {
                core.applyAll(Action.OpenChatStored(chat))
                val patch = core.drain(chat)
                assertEquals(patch.version.toLong(), wakes.remove())
                assertEquals(chat, result.first, patch.ops)
                assertEquals(chat, result.second, patch.has_more)
                assertEquals("revision", patch.history)
                assertEquals(12L, patch.covered)
                assertTrue(patch.loaded_once)
                assertFalse(patch.verified)
            }
        }
        assertTrue(wakes.isEmpty())
    }
}
