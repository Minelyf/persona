package persona.buildlogic

import java.io.File
import java.nio.file.Files
import org.gradle.testfixtures.ProjectBuilder
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class LintPartialResultsTest {
    @Test fun canonicalizerIgnoresNonLintClasspathGracefully() {
        val temp = Files.createTempDirectory("lint-partial-results-test").toFile()
        try {
            val moduleDir = File(temp, "demo").apply { mkdirs() }
            val dataFile = File(moduleDir, "data").apply { writeBytes(byteArrayOf(1, 2, 3, 4)) }
            val fakeJar = File(temp, "empty.jar").apply { writeBytes(byteArrayOf()) }
            // When lint-checks internals are absent (for example an incompatible future Lint jar), fail open without corrupting files.
            ThreadConstraintCanonicalizer.canonicalizeAll(listOf(moduleDir), listOf(fakeJar))
            assertTrue(dataFile.isFile)
            assertEquals(listOf<Byte>(1, 2, 3, 4), dataFile.readBytes().toList())
        } finally {
            temp.deleteRecursively()
        }
    }

    @Test fun decouplerClearsDisallowedPropertyAndFileCollectionAndReLocksThem() {
        val project = ProjectBuilder.builder().build()
        val prop = project.objects.property(String::class.java)
        prop.set("upstream-partial-results")
        prop.disallowChanges()

        val files = project.objects.fileCollection()
        files.from(project.file("upstream/partial-results"))
        files.disallowChanges()

        UpstreamLintPartialResultsDecoupler.clearLockedProperty(prop)
        UpstreamLintPartialResultsDecoupler.clearLockedFileCollection(files)

        assertFalse(prop.isPresent)
        assertTrue(files.files.isEmpty())

        var propStillLocked = false
        try {
            prop.set("mutated-after-decouple")
        } catch (_: IllegalStateException) {
            propStillLocked = true
        }
        assertTrue("Property should remain locked with disallowChanges()", propStillLocked)

        var filesStillLocked = false
        try {
            files.from(project.file("other"))
        } catch (_: IllegalStateException) {
            filesStillLocked = true
        }
        assertTrue("ConfigurableFileCollection should remain locked with disallowChanges()", filesStillLocked)
    }
}
