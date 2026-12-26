import java.util.Properties

plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

val localProps = Properties().apply {
    val f = rootProject.file("local.properties")
    if (f.isFile) {
        f.inputStream().use { load(it) }
    }
}

fun escapeBuildConfigString(raw: String): String =
    raw.trim().replace("\\", "\\\\").replace("\"", "\\\"")

fun resolveCompileTimeConfig(
    primaryProp: String,
    secondaryProp: String,
    envName: String,
    localPropKey: String
): String {
    // If an explicit Gradle -P property is passed (including -PagentServerUrl="" for generic builds), honor it directly.
    if (project.hasProperty(primaryProp)) {
        return (project.findProperty(primaryProp) as String?).orEmpty().trim()
    }
    if (project.hasProperty(secondaryProp)) {
        return (project.findProperty(secondaryProp) as String?).orEmpty().trim()
    }
    val fromEnv = System.getenv(envName)?.trim()
    if (!fromEnv.isNullOrEmpty()) {
        return fromEnv
    }
    return localProps.getProperty(localPropKey)?.trim().orEmpty()
}

android {
    namespace = "com.mcms.phonemanager.agent"
    compileSdk = 35

    defaultConfig {
        applicationId = "com.mcms.phonemanager.agent"
        minSdk = 26
        targetSdk = 35

        val propVersionCode = (project.findProperty("versionCode") as String?)?.toIntOrNull()
            ?: System.getenv("APP_VERSION_CODE")?.toIntOrNull()
            ?: 20000
        val propVersionName = (project.findProperty("versionName") as String?)?.takeIf { it.isNotBlank() }
            ?: System.getenv("APP_VERSION_NAME")?.takeIf { it.isNotBlank() }
            ?: "2.0.0"

        versionCode = propVersionCode
        versionName = propVersionName

        // Priority: -PagentServerUrl -> -PserverUrl -> env AGENT_SERVER_URL -> local.properties(agent.serverUrl) -> ""
        val defaultServerUrl = escapeBuildConfigString(
            resolveCompileTimeConfig("agentServerUrl", "serverUrl", "AGENT_SERVER_URL", "agent.serverUrl")
        )
        // Priority: -PagentEnrollmentToken -> -PenrollmentToken -> env AGENT_ENROLLMENT_TOKEN -> local.properties(agent.enrollmentToken) -> ""
        val defaultEnrollToken = escapeBuildConfigString(
            resolveCompileTimeConfig("agentEnrollmentToken", "enrollmentToken", "AGENT_ENROLLMENT_TOKEN", "agent.enrollmentToken")
        )

        buildConfigField("String", "DEFAULT_SERVER_URL", "\"$defaultServerUrl\"")
        buildConfigField("String", "DEFAULT_ENROLLMENT_TOKEN", "\"$defaultEnrollToken\"")
    }

    buildFeatures {
        buildConfig = true
        resValues = false
        shaders = false
        aidl = false
    }

    signingConfigs {
        val ciKeystore = System.getenv("KEYSTORE_FILE")
            ?: System.getenv("ANDROID_KEYSTORE_FILE")
        val localKeystore = rootProject.file("phonemanager-v2.keystore")
        val keystoreFile = when {
            !ciKeystore.isNullOrBlank() && file(ciKeystore).exists() -> file(ciKeystore)
            localKeystore.exists() -> localKeystore
            else -> null
        }

        if (keystoreFile != null) {
            create("release") {
                storeFile = keystoreFile
                storePassword = System.getenv("KEYSTORE_PASSWORD")
                    ?: System.getenv("ANDROID_KEYSTORE_PASSWORD")
                    ?: "PhoneManagerV2"
                keyAlias = System.getenv("KEY_ALIAS")
                    ?: System.getenv("ANDROID_KEY_ALIAS")
                    ?: "phonemanager_v2"
                keyPassword = System.getenv("KEY_PASSWORD")
                    ?: System.getenv("ANDROID_KEY_PASSWORD")
                    ?: "PhoneManagerV2"
                enableV1Signing = true
                enableV2Signing = true
                enableV3Signing = true
            }
        }
    }

    buildTypes {
        debug {
            isMinifyEnabled = false
            isShrinkResources = false
        }
        release {
            isMinifyEnabled = true
            isShrinkResources = true
            signingConfig = signingConfigs.findByName("release")
                ?: signingConfigs.getByName("debug")
            proguardFiles(
                getDefaultProguardFile("proguard-android-optimize.txt"),
                "proguard-rules.pro"
            )
        }
    }

    packaging {
        resources {
            excludes += setOf(
                "META-INF/*.kotlin_module",
                "META-INF/LICENSE*",
                "META-INF/NOTICE*",
                "META-INF/AL2.0",
                "META-INF/LGPL2.1",
                "META-INF/INDEX.LIST",
                "DebugProbesKt.bin",
                "kotlin-tooling-metadata.json",
                "kotlin/**"
            )
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    kotlinOptions {
        jvmTarget = "17"
    }

    testOptions {
        unitTests.isReturnDefaultValues = true
    }
}

dependencies {
    // Strictly zero bloat: ONLY Kotlin coroutines + lightweight OkHttp3!
    // NO appcompat, NO material, NO constraintlayout, NO work-runtime (Room), NO gson, NO native .so!
    implementation("org.jetbrains.kotlinx:kotlinx-coroutines-android:1.9.0")
    implementation("com.squareup.okhttp3:okhttp:4.12.0")

    testImplementation("junit:junit:4.13.2")
    testImplementation("org.jetbrains.kotlinx:kotlinx-coroutines-test:1.9.0")
    testImplementation("org.json:json:20240303")
}
