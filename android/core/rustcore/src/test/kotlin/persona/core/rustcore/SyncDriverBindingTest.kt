package persona.core.rustcore

import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.boolean
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.double
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.long
import kotlinx.serialization.json.put
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Test
import persona.core.domain.FixtureReader
import persona.core.rustcore.wire.Config
import persona.core.rustcore.wire.Effect
import persona.core.rustcore.wire.SyncCommand
import persona.core.rustcore.wire.SyncConfig
import persona.core.rustcore.wire.SyncEffect
import persona.core.rustcore.wire.SyncFrameKind
import persona.core.rustcore.wire.SyncFrameMeta
import persona.core.rustcore.wire.SyncInput
import persona.core.rustcore.wire.SyncMessage
import persona.core.rustcore.wire.SyncPhase
import persona.core.rustcore.wire.SyncReply
import persona.core.rustcore.wire.SyncSocket
import persona.core.rustcore.wire.SyncState
import persona.core.rustcore.wire.SyncTimer
import persona.core.rustcore.wire.SyncTimerKind

/** Real host JNI. Translate only between the JSON fixture notation and generated bincode values. */
class SyncDriverBindingTest {
    private val host = object : CoreHost {
        override fun changed(version: Long) = error("unexpected chat wake")
        override fun run(effect: Effect) = error("unexpected chat effect")
    }

    @Test fun allSyncDriverStepsThroughJni() {
        val cases = FixtureReader.read("sync-driver")
        val manifest = linkedMapOf(
            "resumed_stream_and_replay" to 11, "new_stream_full_and_unnumbered" to 10, "config_and_credential" to 11,
            "empty_stream_hello_never_resumes" to 4, "two_background_wakes" to 11, "foreground_at_wake_deadline" to 9,
            "path_change_and_stalled_socket" to 17, "ordinary_and_rejected" to 17, "ordinary_drop" to 13,
            "restart_fast_window" to 12, "restart_extends_an_existing_drop" to 9,
        )
        assertEquals(manifest.keys.toList(), cases.map { it.value.text("name") })
        var steps = 0
        for ((_, case) in cases) {
            val name = case.text("name")
            val input = case.getValue("input").jsonObject
            val events = input.getValue("events").jsonArray
            val expected = case.getValue("expected").jsonArray
            assertEquals(name, manifest.getValue(name), events.size)
            assertEquals(name, events.size, expected.size)
            RustCore(Config(), host).use { core ->
                val initial = core.sync(SyncCommand.Start(input.text("features")))
                assertEquals(name, input.getValue("initial"), initial.state!!.json())
                assertEquals(name, emptyList<SyncEffect>(), initial.actions)
                for ((i, raw) in events.withIndex()) {
                    val event = raw.jsonObject
                    val reply = core.sync(SyncCommand.Step(event.u64("now"), event.input(), inspect = true))
                    val actual = reply.json()
                    assertEquals("$name step ${i + 1}", expected[i], actual)
                    if (steps++ == 0) {
                        val wrong = reply.copy(actions = reply.actions.reversed())
                        assertNotEquals(expected[i], wrong.json())
                    }
                }
            }
        }
        assertEquals(124, steps)
        println("JNI sync driver: ${cases.size} cases, $steps complete checkpoints")
    }

    @Test fun invalidCommandsFailClosedWithoutReplacingOrAdvancingTheDriver() {
        val start = SyncCommand.Start("v1")
        val cmd = SyncCommand.Step(5uL, SyncInput.Connect(SyncConfig(1uL, 2uL)), true)
        val handle = NativeBridge.create(HostBridge(host), Config().bincodeSerialize())
        check(handle != 0L)
        try {
            val bytes = cmd.bincodeSerialize()
            assertNull(NativeBridge.sync(handle, bytes))
            checkNotNull(NativeBridge.sync(handle, start.bincodeSerialize()))
            for (bad in listOf(byteArrayOf(), bytes.dropLast(1).toByteArray(), bytes + 0.toByte(), start.bincodeSerialize())) {
                assertNull(NativeBridge.sync(handle, bad))
            }
            for (bad in listOf(-1.0, 1.0, Double.NaN, Double.POSITIVE_INFINITY)) {
                val failed = SyncInput.SocketFailed(1uL, null, null, false, bad)
                assertNull(NativeBridge.sync(handle, cmd.copy(now = 6uL, input = failed).bincodeSerialize()))
            }
            val reply = SyncReply.bincodeDeserialize(checkNotNull(NativeBridge.sync(handle, bytes)))
            assertEquals(1uL, reply.state!!.generation)
            assertNull(NativeBridge.sync(handle, cmd.copy(now = 4uL).bincodeSerialize()))
        } finally {
            NativeBridge.destroy(handle)
        }
        assertNull(NativeBridge.sync(handle, start.bincodeSerialize()))
        val core = RustCore(Config(), host)
        core.use {
            it.sync(start)
            val reply = it.sync(cmd.copy(inspect = false))
            assertNull(reply.state)
            assertEquals(2, reply.actions.size)
        }
        assertThrows(IllegalStateException::class.java) { core.sync(start) }
    }

    private fun JsonObject.text(key: String) = getValue(key).jsonPrimitive.content
    private fun JsonObject.u64(key: String) = text(key).toULong()
    private fun JsonObject.flag(key: String) = getValue(key).jsonPrimitive.boolean
    private fun JsonObject.input(): SyncInput = when (val kind = text("kind")) {
        "connect" -> getValue("config").jsonObject.run { SyncInput.Connect(SyncConfig(u64("hub"), u64("credential"))) }
        "renew_credential" -> SyncInput.RenewCredential(u64("old"), u64("new"))
        "foreground" -> SyncInput.Foreground
        "background" -> SyncInput.Background
        "wake_push" -> SyncInput.WakePush
        "ensure_connected" -> SyncInput.EnsureConnected
        "reconnect_now" -> SyncInput.ReconnectNow
        "network_path" -> SyncInput.NetworkPath(flag("up"))
        "frame" -> SyncInput.Frame(u64("generation"), getValue("meta").jsonObject.run {
            val frame = when (text("kind")) {
                "hello" -> SyncFrameKind.Hello
                "broadcast" -> SyncFrameKind.Broadcast
                "restarting" -> SyncFrameKind.Restarting
                "private_extension" -> SyncFrameKind.PrivateExtension
                else -> error("unknown frame kind")
            }
            SyncFrameMeta(frame, get("stream")?.jsonPrimitive?.contentOrNull, get("seq")?.jsonPrimitive?.long,
                get("resumed")?.jsonPrimitive?.boolean ?: false)
        })
        "socket_health" -> SyncInput.SocketHealth(u64("generation"), flag("stalled"))
        "socket_failed" -> SyncInput.SocketFailed(u64("generation"), get("close_code")?.jsonPrimitive?.content?.toUShort(),
            get("http_status")?.jsonPrimitive?.content?.toUShort(), get("closed_quiet")?.jsonPrimitive?.boolean ?: false,
            getValue("jitter").jsonPrimitive.double)
        "tick" -> SyncInput.Tick(getValue("timer").jsonObject.run {
            val timer = when (text("kind")) {
                "reconnect" -> SyncTimerKind.Reconnect
                "grace" -> SyncTimerKind.Grace
                "phase" -> SyncTimerKind.Phase
                "suspend" -> SyncTimerKind.Suspend
                else -> error("unknown timer")
            }
            SyncTimer(timer, u64("id"), u64("at"))
        })
        else -> error("unknown event $kind")
    }

    private fun SyncConfig.json() = buildJsonObject {
        put("hub", JsonPrimitive(hub)); put("credential", JsonPrimitive(credential))
    }

    private fun SyncTimer.json() = buildJsonObject {
        put("kind", when (kind) {
            SyncTimerKind.Reconnect -> "reconnect"
            SyncTimerKind.Grace -> "grace"
            SyncTimerKind.Phase -> "phase"
            SyncTimerKind.Suspend -> "suspend"
        })
        put("id", JsonPrimitive(id)); put("at", JsonPrimitive(at))
    }

    private fun SyncPhase.text() = when (this) {
        SyncPhase.Online -> "online"
        SyncPhase.Waiting -> "waiting"
        SyncPhase.Connecting -> "connecting"
        SyncPhase.Rejected -> "rejected"
    }

    private fun SyncState.json() = buildJsonObject {
        put("config", config?.json() ?: JsonNull)
        put("socket", when (socket) {
            SyncSocket.Idle -> "idle"
            SyncSocket.Connecting -> "connecting"
            SyncSocket.Connected -> "connected"
            SyncSocket.Failed -> "failed"
        })
        put("generation", JsonPrimitive(generation))
        put("cursor", cursor?.let { buildJsonObject { put("stream", it.stream); put("seq", it.seq) } } ?: JsonNull)
        put("resumed", resumed); put("stalled", stalled); put("rejected", rejected); put("restart_notice", restart_notice)
        put("backoff_ms", JsonPrimitive(backoff_ms))
        put("drop", drop?.let { buildJsonObject {
            put("origin", JsonPrimitive(it.origin)); put("since", JsonPrimitive(it.since)); put("restart", it.restart)
            put("fast_tries", JsonPrimitive(it.fast_tries)); put("tries", JsonPrimitive(it.tries)); put("grace_over", it.grace_over)
        } } ?: JsonNull)
        put("background", background); put("suspended", suspended); put("network_up", network_up); put("shown", shown.text())
        put("timer_serial", JsonPrimitive(timer_serial)); put("timers", JsonArray(timers.map { it.json() }))
    }

    private fun SyncEffect.json(): JsonElement = buildJsonObject {
        fun kind(name: String, generation: ULong? = null) {
            put("kind", name)
            if (generation != null) put("generation", JsonPrimitive(generation))
        }
        when (val a = this@json) {
            is SyncEffect.OpenSocket -> {
                kind("open_socket", a.generation); put("config", a.config.json())
                put("query", JsonArray(a.query.map { pair -> JsonArray(pair.map { JsonPrimitive(it) }) }))
            }
            is SyncEffect.CloseSocket -> { kind("close_socket", a.generation); put("code", a.code.toInt()) }
            is SyncEffect.SendWs -> {
                kind("send_ws", a.generation)
                put("message", when (a.message) { SyncMessage.ClientHello -> "client_hello" })
            }
            is SyncEffect.DidConnect -> { kind("did_connect", a.generation); put("refetch", a.refetch) }
            is SyncEffect.Ping -> kind("ping", a.generation)
            is SyncEffect.Schedule -> { kind("schedule"); put("timer", a.timer.json()) }
            is SyncEffect.CancelTimer -> { kind("cancel_timer"); put("timer", a.timer.json()) }
            is SyncEffect.ShowPhase -> { kind("show_phase"); put("phase", a.phase.text()) }
        }
    }

    private fun SyncReply.json() = buildJsonObject {
        put("state", checkNotNull(state).json())
        put("actions", JsonArray(actions.map { it.json() }))
    }
}
