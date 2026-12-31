package persona.buildlogic

import com.android.build.gradle.internal.lint.AndroidLintAnalysisTask
import com.android.build.gradle.internal.lint.ArtifactInput
import java.io.File
import java.lang.reflect.Array as ReflectArray
import java.lang.reflect.Field
import java.lang.reflect.Modifier
import java.lang.reflect.Proxy
import java.net.URLClassLoader
import java.nio.file.Files
import java.nio.file.StandardCopyOption
import java.util.Collections
import java.util.IdentityHashMap
import java.util.concurrent.ConcurrentHashMap
import org.gradle.api.Action
import org.gradle.api.Project
import org.gradle.api.Task
import org.gradle.api.file.ConfigurableFileCollection
import org.gradle.api.file.DirectoryProperty
import org.gradle.api.file.FileCollection
import org.gradle.api.logging.Logging
import org.gradle.api.provider.Property

/**
 * Configures Android Lint partial-result determinism and parallel module analysis (#50900, #51856):
 *
 * 1. **Per-component parallel analysis without the 5-hop serial chain**: AGP 9.5's default
 *    `android.experimental.lint.analysisPerComponent=true` runs `main`, `unitTest`, and `androidTest` lint analysis
 *    in parallel with separate cache keys (unlike deprecated `analysisPerComponent=false`, which fuses them serially
 *    into one worker JVM and regressed `:feature:settings:lintAnalyzeDebug` from ~2m28s to ~4m20s). However,
 *    `ArtifactInput.initializeProjectDependencyLintArtifacts` also wires upstream `LINT_PARTIAL_RESULTS` as
 *    `@InputFiles` of downstream main `AndroidLintAnalysisTask`s, creating a 5-hop serial chain
 *    (`:core:designsystem -> :feature:inbox -> :feature:chat -> :feature:assistant -> :app`) and cascading cache misses.
 *    Clearing those analysis-time partial-result inputs on `AndroidLintAnalysisTask` matches AGP's own
 *    `analysisPerComponent=false` analysis-phase semantics while keeping `lintReportDebug` (`AndroidLintTask`,
 *    `LintMode.REPORTING`) untouched so every module's `main`, `unitTest`, and `androidTest` partial results are still
 *    merged with zero coverage loss.
 *
 * 2. **Deterministic `ThreadConstraint` partial-result bytes**: `InferredThreadDetector` (`JoinEffectDetector`)
 *    serializes unsorted enum-keyed sets/maps whose `Enum.hashCode()` varies per JVM. Canonicalizing those files in
 *    `AndroidLintAnalysisTask.doLast` keeps partial-result outputs byte-deterministic across runners.
 */
fun Project.configureDeterministicLintPartialResults() {
    tasks.withType(AndroidLintAnalysisTask::class.java).configureEach {
        val partialDir: DirectoryProperty = partialResultsDirectory
        val lintClasspath: FileCollection = lintTool.classpath
        doLast(CanonicalizeThreadConstraintAction(partialDir, lintClasspath))
    }
    // AGP registers AndroidLintAnalysisTask in its own afterEvaluate via TaskFactoryUtils.registerTask, whose
    // PerComponentCreationAction runs AFTER any configureEach registered earlier at plugin-apply time. Registering
    // the decoupler in afterEvaluate ensures our configureEach executes AFTER AGP's PerComponentCreationAction has
    // populated variantInputs.mainArtifact and before Gradle resolves the task dependency graph (#51856).
    afterEvaluate {
        tasks.withType(AndroidLintAnalysisTask::class.java).configureEach {
            UpstreamLintPartialResultsDecoupler.decouple(this)
        }
    }
}

internal object UpstreamLintPartialResultsDecoupler {
    private val logger = Logging.getLogger(UpstreamLintPartialResultsDecoupler::class.java)
    private const val DISALLOW_CHANGES_BIT = 0x04

    fun decouple(task: AndroidLintAnalysisTask) {
        val variantInputs = task.variantInputs
        listOfNotNull<ArtifactInput>(
            variantInputs.mainArtifact.orNull,
            variantInputs.testArtifact.orNull,
            variantInputs.androidTestArtifact.orNull,
            variantInputs.testFixturesArtifact.orNull,
        ).forEach(::decoupleArtifactInput)
    }

    internal fun decoupleArtifactInput(artifact: ArtifactInput) {
        clearLockedProperty(artifact.runtimeLintPartialResults)
        clearLockedProperty(artifact.compileLintPartialResults)
        clearLockedFileCollection(artifact.runtimeLintPartialResultsFileCollection)
        clearLockedFileCollection(artifact.compileLintPartialResultsFileCollection)
    }

    internal fun clearLockedProperty(property: Property<*>) {
        withChangesTemporarilyAllowed(property, "state") {
            property.unset()
        }
    }

    internal fun clearLockedFileCollection(collection: ConfigurableFileCollection) {
        withChangesTemporarilyAllowed(collection, "valueState") {
            collection.setFrom(emptyList<Any>())
        }
    }

    private fun withChangesTemporarilyAllowed(target: Any, stateFieldName: String, mutate: () -> Unit) {
        try {
            val stateField = findField(target.javaClass, stateFieldName) ?: return
            stateField.isAccessible = true
            val state = stateField.get(target) ?: return
            val flagsField = findField(state.javaClass, "flags") ?: return
            flagsField.isAccessible = true
            val originalFlags = flagsField.getByte(state).toInt()
            val wasDisallowed = (originalFlags and DISALLOW_CHANGES_BIT) != 0
            if (wasDisallowed) {
                flagsField.setByte(state, (originalFlags and DISALLOW_CHANGES_BIT.inv()).toByte())
            }
            try {
                mutate()
            } finally {
                if (wasDisallowed) {
                    val updatedFlags = flagsField.getByte(state).toInt()
                    flagsField.setByte(state, (updatedFlags or DISALLOW_CHANGES_BIT).toByte())
                }
            }
        } catch (error: ReflectiveOperationException) {
            logger.info("Skipping analysis-time lint partial-result decoupling for unsupported Gradle internals: {}", error.message)
        } catch (error: RuntimeException) {
            logger.info("Skipping analysis-time lint partial-result decoupling: {}", error.message)
        }
    }

    private fun findField(type: Class<*>, name: String): Field? {
        var current: Class<*>? = type
        while (current != null && current != Any::class.java) {
            try {
                return current.getDeclaredField(name)
            } catch (_: NoSuchFieldException) {
                current = current.superclass
            }
        }
        return null
    }
}

internal class CanonicalizeThreadConstraintAction(
    private val partialResultsDirectory: DirectoryProperty,
    private val lintClasspath: FileCollection,
) : Action<Task> {
    override fun execute(task: Task) {
        // AndroidLintAnalysisTask submits lint work asynchronously via WorkerExecutor without calling await();
        // wait for that work to complete before canonicalizing partial results and before Gradle caches outputs.
        (task as? AndroidLintAnalysisTask)?.workerExecutor?.await()
        val root = partialResultsDirectory.orNull?.asFile ?: return
        val threadConstraintRoot = listOf(File(root, "ThreadConstraint"), File(root, "out/ThreadConstraint"))
            .firstOrNull { it.isDirectory }
            ?: return
        val moduleDirs = threadConstraintRoot.listFiles()?.filter { it.isDirectory && File(it, "data").isFile }
            ?: return
        if (moduleDirs.isEmpty()) return
        val jars = lintClasspath.files.filter { it.isFile }
        if (jars.isEmpty()) return
        ThreadConstraintCanonicalizer.canonicalizeAll(moduleDirs, jars)
    }
}

internal object ThreadConstraintCanonicalizer {
    private val logger = Logging.getLogger(ThreadConstraintCanonicalizer::class.java)
    private const val DETECTOR_CLASS = "com.android.tools.lint.checks.InferredThreadDetector"
    private const val JOIN_EFFECT_CLASS = "com.android.tools.lint.checks.fx.JoinEffectDetector"
    private const val ENCODER_CLASS = "com.android.tools.lint.checks.fx.utils.Encoder"
    private const val ENCODER_KT_CLASS = "com.android.tools.lint.checks.fx.utils.EncoderKt"
    private const val ENCODER_COMPANION_CLASS = "com.android.tools.lint.checks.fx.utils.Encoder\$Companion"
    private const val ENCODER_ADAPTER_CLASS = "com.android.tools.lint.checks.fx.utils.Encoder\$Adapter"
    private const val ENCODER_DELAY_CLASS = "com.android.tools.lint.checks.fx.utils.Encoder\$Delay"
    private const val SET_TO_CLASS = "com.android.tools.lint.checks.fx.utils.Encoder\$Companion\$set\$1"
    private const val MAP_TO_CLASS = "com.android.tools.lint.checks.fx.utils.Encoder\$Companion\$map\$2"

    // Reuse one URLClassLoader per immutable lint classpath key within a Gradle daemon lifetime.
    private val loaders = ConcurrentHashMap<String, URLClassLoader>()

    fun canonicalizeAll(moduleDirs: List<File>, lintJars: List<File>) {
        val loader = loaderFor(lintJars)
        val helper = try {
            LoadedRuntime(loader)
        } catch (error: ReflectiveOperationException) {
            logger.info("Skipping ThreadConstraint canonicalization for unsupported Lint internals: {}", error.message)
            return
        }
        for (dir in moduleDirs.sortedBy { it.name }) {
            helper.canonicalizeDirectory(dir)
        }
    }

    private fun loaderFor(lintJars: List<File>): URLClassLoader {
        val sorted = lintJars.sortedBy { it.absolutePath }
        val key = sorted.joinToString("\n") { "${it.absolutePath}:${it.length()}:${it.lastModified()}" }
        return loaders.computeIfAbsent(key) {
            URLClassLoader(sorted.map { it.toURI().toURL() }.toTypedArray(), null)
        }
    }

    private class LoadedRuntime(private val loader: ClassLoader) {
        private val detClass = loader.loadClass(DETECTOR_CLASS)
        private val jedClass = loader.loadClass(JOIN_EFFECT_CLASS)
        private val encoderClass = loader.loadClass(ENCODER_CLASS)
        private val encoderKtClass = loader.loadClass(ENCODER_KT_CLASS)
        private val companionClass = loader.loadClass(ENCODER_COMPANION_CLASS)
        private val adapterClass = loader.loadClass(ENCODER_ADAPTER_CLASS)
        private val set1Class = loader.loadClass(SET_TO_CLASS)
        private val map2Class = loader.loadClass(MAP_TO_CLASS)
        private val pairClass = loader.loadClass("kotlin.Pair")
        private val func1Class = loader.loadClass("kotlin.jvm.functions.Function1")

        private val summaryField = jedClass.getDeclaredField("summaryEncoder").apply { isAccessible = true }
        private val methodIdField = jedClass.getDeclaredField("methodIdEncoder").apply { isAccessible = true }
        private val toField = adapterClass.getDeclaredField("to").apply { isAccessible = true }
        private val pairFirst = pairClass.getMethod("getFirst")
        private val pairSecond = pairClass.getMethod("getSecond")
        private val pairCtor = pairClass.getConstructor(Any::class.java, Any::class.java)
        private val internedString = companionClass.getMethod("getInternedString")
            .invoke(encoderClass.getField("Companion").get(null))
        private val internArrayType = ReflectArray.newInstance(encoderClass, 0).javaClass
        private val decodeFromDir = encoderKtClass.getMethod(
            "decodeFromDir", encoderClass, String::class.java, internArrayType,
        )
        private val encodeToDir = encoderKtClass.getMethod(
            "encodeToDir", encoderClass, Any::class.java, String::class.java, internArrayType,
        )
        private val fieldCache = HashMap<Class<*>, List<Field>>()

        fun canonicalizeDirectory(dir: File) {
            val detector = detClass.getDeclaredConstructor().newInstance()
            val summaryEncoder = summaryField.get(detector)
            val methodIdEncoder = methodIdField.get(detector)
            val interns = ReflectArray.newInstance(encoderClass, 2)
            ReflectArray.set(interns, 0, methodIdEncoder)
            ReflectArray.set(interns, 1, internedString)

            val decoded = decodeFromDir.invoke(null, summaryEncoder, dir.absolutePath, interns)
            val classIds = pairFirst.invoke(decoded) as List<*>
            val summaries = pairSecond.invoke(decoded) as List<*>
            if (classIds.isEmpty()) return

            val order = (classIds.indices).sortedBy { classIds[it].toString() }
            val sortedIds = order.map { classIds[it] }
            val sortedSummaries = order.map { summaries[it] }
            val sortedPair = pairCtor.newInstance(sortedIds, sortedSummaries)

            val keyCache = IdentityHashMap<Any, String>()
            val sortedSetTo = proxyFunction1 { arg ->
                val list = ArrayList<Any?>()
                for (item in (arg as Iterable<*>)) list.add(item)
                list.sortBy { canonicalKey(it, keyCache) }
                list
            }
            val sortedMapTo = proxyFunction1 { arg ->
                val map = arg as Map<*, *>
                val pairs = ArrayList<Any>(map.size)
                for ((k, v) in map.entries) {
                    pairs.add(pairCtor.newInstance(k, v))
                }
                pairs.sortBy { pair ->
                    canonicalKey(pairFirst.invoke(pair), keyCache) + "=>" +
                        canonicalKey(pairSecond.invoke(pair), keyCache)
                }
                pairs
            }

            val visited = Collections.newSetFromMap(IdentityHashMap<Any, Boolean>())
            patchEncoders(summaryEncoder, visited, sortedSetTo, sortedMapTo)
            patchEncoders(methodIdEncoder, visited, sortedSetTo, sortedMapTo)

            val staging = Files.createTempDirectory(dir.parentFile.toPath(), ".canon-").toFile()
            try {
                encodeToDir.invoke(null, summaryEncoder, sortedPair, staging.absolutePath, interns)
                // Remove any stale files and move canonical data* files into place atomically.
                val produced = staging.listFiles().orEmpty().associateBy { it.name }
                for (existing in dir.listFiles().orEmpty()) {
                    if (existing.name !in produced) {
                        existing.delete()
                    }
                }
                for ((name, file) in produced) {
                    Files.move(
                        file.toPath(),
                        File(dir, name).toPath(),
                        StandardCopyOption.REPLACE_EXISTING,
                    )
                }
            } finally {
                staging.deleteRecursively()
            }
        }

        private fun proxyFunction1(body: (Any?) -> Any?): Any {
            val anchor = Any()
            return Proxy.newProxyInstance(loader, arrayOf(func1Class)) { _, method, args ->
                if (method.name == "invoke") {
                    body(args?.firstOrNull())
                } else {
                    method.invoke(anchor, *(args ?: emptyArray()))
                }
            }
        }

        private fun patchEncoders(
            obj: Any?,
            visited: MutableSet<Any>,
            sortedSetTo: Any,
            sortedMapTo: Any,
        ) {
            if (obj == null || !visited.add(obj)) return
            val cls = obj.javaClass
            if (cls.isArray) {
                val len = ReflectArray.getLength(obj)
                for (i in 0 until len) {
                    patchEncoders(ReflectArray.get(obj, i), visited, sortedSetTo, sortedMapTo)
                }
                return
            }
            if (cls.name == ENCODER_DELAY_CLASS) {
                val getDelegate = cls.getDeclaredMethod("getDelegate").apply { isAccessible = true }
                patchEncoders(getDelegate.invoke(obj), visited, sortedSetTo, sortedMapTo)
                return
            }
            if (adapterClass.isInstance(obj)) {
                val to = toField.get(obj)
                if (set1Class.isInstance(to)) {
                    toField.set(obj, sortedSetTo)
                } else if (map2Class.isInstance(to)) {
                    toField.set(obj, sortedMapTo)
                }
            }
            if (cls.name.startsWith("com.android.tools.lint.checks.fx.")) {
                for (field in instanceFieldsOf(cls)) {
                    val value = field.get(obj) ?: continue
                    val valueClass = value.javaClass
                    if (valueClass.isArray || valueClass.name.startsWith("com.android.tools.lint.checks.fx.")) {
                        patchEncoders(value, visited, sortedSetTo, sortedMapTo)
                    }
                }
            }
        }

        private fun canonicalKey(obj: Any?, cache: IdentityHashMap<Any, String>): String =
            canonicalKey(obj, cache, Collections.newSetFromMap(IdentityHashMap()))

        private fun canonicalKey(
            obj: Any?,
            cache: IdentityHashMap<Any, String>,
            active: MutableSet<Any>,
        ): String {
            if (obj == null) return "null"
            if (obj is String) return "S:$obj"
            if (obj is Number || obj is Boolean || obj is Char) return obj.toString()
            if (obj is Enum<*>) return "${obj.javaClass.name}#${obj.ordinal}"
            cache[obj]?.let { return it }
            if (!active.add(obj)) return "<cycle:${obj.javaClass.name}>"
            val result = try {
                when (obj) {
                    is Set<*> -> obj.map { canonicalKey(it, cache, active) }.sorted().joinToString(",", "{", "}")
                    is Map<*, *> -> obj.entries
                        .map { (k, v) -> "${canonicalKey(k, cache, active)}=${canonicalKey(v, cache, active)}" }
                        .sorted()
                        .joinToString(",", "M{", "}")
                    is List<*> -> obj.joinToString(",", "[", "]") { canonicalKey(it, cache, active) }
                    else -> {
                        val cls = obj.javaClass
                        val name = cls.name
                        if (name.startsWith("com.android.tools.lint.checks.") || name == "kotlin.Pair") {
                            val fields = instanceFieldsOf(cls)
                            val sb = StringBuilder(name).append('(')
                            for (i in fields.indices) {
                                val f = fields[i]
                                if (i > 0) sb.append(',')
                                sb.append(f.name).append('=').append(canonicalKey(f.get(obj), cache, active))
                            }
                            sb.append(')').toString()
                        } else {
                            "$name:$obj"
                        }
                    }
                }
            } finally {
                active.remove(obj)
            }
            if (active.isEmpty()) cache[obj] = result
            return result
        }

        private fun instanceFieldsOf(cls: Class<*>): List<Field> = fieldCache.computeIfAbsent(cls) { c ->
            val fields = ArrayList<Field>()
            var cur: Class<*>? = c
            while (cur != null && cur != Any::class.java && !cur.name.startsWith("java.")) {
                for (f in cur.declaredFields) {
                    if (!Modifier.isStatic(f.modifiers) && !f.name.contains("cached")) {
                        f.isAccessible = true
                        fields.add(f)
                    }
                }
                cur = cur.superclass
            }
            fields.sortBy { it.name }
            fields
        }
    }
}
