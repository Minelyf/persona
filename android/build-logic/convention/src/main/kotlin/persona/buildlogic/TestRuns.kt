package persona.buildlogic

import org.gradle.api.Project
import org.gradle.api.tasks.testing.Test

/**
 * A `--tests` run executes its tests: its test tasks neither take a result from the build cache nor store one (#10712).
 *
 * Robolectric screenshot tests write their PNGs to the module's `build/<name>-shots/`, which no task declares, so a
 * result restored from the cache draws nothing and leaves whatever an older run drew. Cache keys match across worktrees,
 * so that result can come from another checkout. A targeted run is how one captures screenshots (and many tests that
 * draw them are not named `*ShotsTest`), so every `--tests` run skips the cache; whole-suite runs, as CI's, keep it.
 * A test task that is UP-TO-DATE ran last time with the same inputs, so its pictures are still the ones it drew.
 */
fun Project.configureFilteredTestRuns() {
    // Opt-in intra-module test fork parallelism and worker heap/recycle tuning for high-CPU/memory CI runners (#50718,
    // #51464); local builds keep their 16 GB-friendly defaults. Modules whose tests require serial execution or
    // per-class isolation (e.g. :core:domain shadow JNI counters, :core:data Room per-test forks) declare explicit
    // `maxParallelForks = 1` / `forkEvery = 1` overrides; those per-class `forkEvery = 1` tasks stay at 1 even when
    // CI raises the Robolectric recycling threshold via `persona.testForkEvery`.
    val configuredForks = parsePositiveIntProperty("persona.testMaxParallelForks")
    val configuredForkEvery = parsePositiveLongProperty("persona.testForkEvery")
    val configuredMaxHeap = providers.gradleProperty("persona.testMaxHeapSize").orNull?.trim()?.takeIf { it.isNotEmpty() }
    if (configuredMaxHeap != null) {
        require(Regex("""[1-9][0-9]*[mMgG]""").matches(configuredMaxHeap)) {
            "persona.testMaxHeapSize must look like 1536m or 2g (got '$configuredMaxHeap')"
        }
    }
    if (configuredForks != null && configuredForks > 1) {
        tasks.withType(Test::class.java).configureEach {
            maxParallelForks = configuredForks
        }
    }
    if (configuredForkEvery != null || configuredMaxHeap != null) {
        // Apply after build scripts configure module defaults (such as forkEvery = 40 / maxHeapSize = "1536m") while
        // preserving strict per-class isolation (forkEvery == 1L).
        afterEvaluate {
            tasks.withType(Test::class.java).configureEach {
                if (configuredForkEvery != null && forkEvery > 1L) {
                    forkEvery = configuredForkEvery
                }
                if (configuredMaxHeap != null && !maxHeapSize.isNullOrEmpty()) {
                    maxHeapSize = configuredMaxHeap
                }
            }
        }
    }

    // The requested tasks and their options are part of the configuration cache's key, so reading them here is safe.
    val filtered = gradle.startParameter.taskRequests.any { request ->
        request.args.any { it == "--tests" || it.startsWith("--tests=") }
    }
    if (!filtered) return
    tasks.withType(Test::class.java).configureEach {
        outputs.doNotCacheIf("a --tests run draws screenshots, which the build cache does not hold") { true }
    }
}

private fun Project.parsePositiveIntProperty(name: String): Int? {
    val raw = providers.gradleProperty(name).orNull?.trim()
    if (raw.isNullOrEmpty()) return null
    val parsed = raw.toIntOrNull()
    require(parsed != null && parsed >= 1) {
        "$name must be a positive integer (got '$raw')"
    }
    return parsed
}

private fun Project.parsePositiveLongProperty(name: String): Long? {
    val raw = providers.gradleProperty(name).orNull?.trim()
    if (raw.isNullOrEmpty()) return null
    val parsed = raw.toLongOrNull()
    require(parsed != null && parsed >= 1L) {
        "$name must be a positive integer (got '$raw')"
    }
    return parsed
}

