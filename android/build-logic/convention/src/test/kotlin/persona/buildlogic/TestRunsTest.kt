package persona.buildlogic

import java.nio.file.Files
import org.gradle.api.tasks.testing.Test
import org.gradle.testfixtures.ProjectBuilder
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test as JUnitTest

class TestRunsTest {
    private fun projectWithProperties(properties: Map<String, String>): org.gradle.api.Project {
        val dir = Files.createTempDirectory("persona-test-runs-").toFile()
        dir.deleteOnExit()
        dir.resolve("gradle.properties").writeText(
            properties.entries.joinToString("\n") { (k, v) -> "$k=$v" } + "\n",
        )
        return ProjectBuilder.builder().withProjectDir(dir).build()
    }

    @JUnitTest fun tunesRobolectricForksHeapAndForkEveryWhilePreservingPerClassIsolation() {
        val project = projectWithProperties(
            mapOf(
                "persona.testMaxParallelForks" to "12",
                "persona.testForkEvery" to "120",
                "persona.testMaxHeapSize" to "2048m",
            ),
        )

        project.configureFilteredTestRuns()

        val robolectric = project.tasks.register("robolectricTest", Test::class.java) {
            maxHeapSize = "1536m"
            forkEvery = 40
        }
        val isolated = project.tasks.register("isolatedTest", Test::class.java) {
            maxParallelForks = 1
            forkEvery = 1
        }
        val plain = project.tasks.register("plainTest", Test::class.java) {}

        // Trigger afterEvaluate callbacks as Gradle does at the end of project configuration.
        (project as org.gradle.api.internal.project.ProjectInternal).evaluate()

        assertEquals(12, robolectric.get().maxParallelForks)
        assertEquals(120L, robolectric.get().forkEvery)
        assertEquals("2048m", robolectric.get().maxHeapSize)

        // Strict per-class isolation (forkEvery == 1) and explicit maxParallelForks = 1 are preserved.
        assertEquals(1, isolated.get().maxParallelForks)
        assertEquals(1L, isolated.get().forkEvery)

        // Plain tasks without an explicit module forkEvery/maxHeapSize keep their defaults.
        assertEquals(12, plain.get().maxParallelForks)
        assertEquals(0L, plain.get().forkEvery)
        assertNull(plain.get().maxHeapSize)
    }

    @JUnitTest(expected = IllegalArgumentException::class)
    fun rejectsInvalidMaxHeapFormat() {
        val project = projectWithProperties(mapOf("persona.testMaxHeapSize" to "2gb"))
        project.configureFilteredTestRuns()
    }

    @JUnitTest(expected = IllegalArgumentException::class)
    fun rejectsNonPositiveForkEvery() {
        val project = projectWithProperties(mapOf("persona.testForkEvery" to "0"))
        project.configureFilteredTestRuns()
    }
}
