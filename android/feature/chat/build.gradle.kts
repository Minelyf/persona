import com.android.build.gradle.tasks.factory.AndroidUnitTest

plugins {
    id("persona.android.library")
    // Its tests expect CoreText in Simplified Chinese (CoreTextFallback).
    id("persona.coretext.zh")
    id("persona.compose")
    id("persona.hilt")
}

android {
    namespace = "persona.feature.chat"
    buildFeatures { buildConfig = true }
    defaultConfig {
        buildConfigField("boolean", "FOCUS_LAB", (providers.gradleProperty("personaFocusLab").orNull == "true").toString())
    }
    // A message's source line is drawn on the JVM (Robolectric's native graphics) for its screenshots.
    testOptions {
        unitTests {
            isIncludeAndroidResources = true
            all {
                // Robolectric resource/theme tables and Compose state grow across 300+ test classes; recycle the worker
                // every 40 classes under a bounded 1.5 GiB heap (fits 2 parallel CI workers) and fail fast on OOM.
                it.maxHeapSize = "1536m"
                it.forkEvery = 40
                it.jvmArgs("-XX:+ExitOnOutOfMemoryError")
            }
        }
    }
    defaultConfig { testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner" }
}

dependencies {
    implementation(project(":core:contracts"))
    implementation(project(":core:domain"))
    implementation(project(":core:designsystem"))
    implementation(project(":core:chatlist"))
    implementation(project(":core:navigation"))
    implementation(project(":core:moduleapi"))
    implementation(project(":feature:inbox"))
    implementation(project(":feature:files"))
    implementation(libs.androidx.activity)
    implementation(libs.androidx.webkit)
    implementation(libs.compose.ui)
    implementation(libs.compose.material3)
    implementation(libs.androidx.lifecycle.compose)
    implementation(libs.androidx.core)
    implementation(libs.androidx.navigation3.runtime)
    implementation(libs.coroutines.android)
    implementation(libs.serialization.json)
    implementation(libs.markdown)
    implementation(libs.coil.compose)
    testImplementation(libs.junit)
    testImplementation(libs.coroutines.test)
    testImplementation(project(":core:hub"))
    testImplementation(project(":core:data"))
    testImplementation("com.squareup.okhttp3:mockwebserver:${libs.versions.okhttp.get()}")
    testImplementation(platform(libs.compose.bom))
    testImplementation("androidx.compose.ui:ui-test-junit4")
    testImplementation("androidx.compose.ui:ui-test-manifest")
    testImplementation("org.robolectric:robolectric:4.17")
    testImplementation("androidx.test.ext:junit:1.3.0")
    androidTestImplementation(platform(libs.compose.bom))
    androidTestImplementation("androidx.compose.ui:ui-test-junit4")
    androidTestImplementation("androidx.test:runner:1.7.0")
    androidTestImplementation("androidx.test.ext:junit:1.3.0")
}

// Complementary, build-cacheable debug unit-test shards for CI (#51464):
//   - testDebugUnitTestShots: include("**/*Shots*.class") (~134 classes / ~805 tests)
//   - testDebugUnitTestCore:  exclude("**/*Shots*.class") (~370 classes / ~2,419 tests)
// Because both tasks use the exact same pattern as include vs exclude, every compiled test class belongs to
// exactly one shard with zero omissions or overlap, while `:feature:chat:test` and `:feature:chat:testDebugUnitTest`
// stay untouched for local whole-suite and `--tests` runs.
val chatShotsTestPattern = "**/*Shots*.class"

fun registerChatDebugUnitTestShard(taskName: String, includeShots: Boolean) =
    tasks.register<Test>(taskName) {
        group = "verification"
        description = if (includeShots) {
            "Runs :feature:chat debug unit tests matching $chatShotsTestPattern."
        } else {
            "Runs :feature:chat debug unit tests excluding $chatShotsTestPattern."
        }
        maxHeapSize = "1536m"
        forkEvery = 40
        systemProperty("java.awt.headless", "true")
        jvmArgs(
            "--add-opens=java.base/java.io=ALL-UNNAMED",
            "--add-exports=java.base/jdk.internal.access=ALL-UNNAMED",
            "-XX:+ExitOnOutOfMemoryError",
        )
        if (includeShots) {
            include(chatShotsTestPattern)
        } else {
            exclude(chatShotsTestPattern)
        }
        reports.junitXml.outputLocation.set(layout.buildDirectory.dir("test-results/$taskName"))
        reports.html.outputLocation.set(layout.buildDirectory.dir("reports/tests/$taskName"))
    }

val chatShotsShard = registerChatDebugUnitTestShard("testDebugUnitTestShots", includeShots = true)
val chatCoreShard = registerChatDebugUnitTestShard("testDebugUnitTestCore", includeShots = false)

// Wire upstream inputs directly from `testDebugUnitTest`'s FileCollections/Providers inside `afterEvaluate` rather than
// `baseProvider.map { ... }`, because `TaskProvider.map` implicitly adds `dependsOn(testDebugUnitTest)` and would run
// the entire unsharded suite before every shard.
afterEvaluate {
    val base = tasks.named("testDebugUnitTest", AndroidUnitTest::class.java).get()
    for (shardProvider in listOf(chatShotsShard, chatCoreShard)) {
        shardProvider.configure {
            testClassesDirs = base.testClassesDirs
            classpath = base.classpath
            inputs.files(base.testConfigInputs.resourceApk)
                .withPropertyName("androidResourceApk")
                .withPathSensitivity(PathSensitivity.RELATIVE)
            inputs.files(base.testConfigInputs.mergedAssets)
                .withPropertyName("androidMergedAssets")
                .withPathSensitivity(PathSensitivity.RELATIVE)
            inputs.files(base.testConfigInputs.mergedManifest)
                .withPropertyName("androidMergedManifest")
                .withPathSensitivity(PathSensitivity.RELATIVE)
        }
    }
}

