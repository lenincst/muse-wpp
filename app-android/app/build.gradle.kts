import java.util.Properties

plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
    id("org.jetbrains.kotlin.plugin.compose")
}

// Versão única do app: altere aqui (ou passe -PversionName=... -PversionCode=...).
val appVersionName = (findProperty("versionName") as String?) ?: "1.0.0"
val appVersionCode = ((findProperty("versionCode") as String?) ?: "1").toInt()

// Endereços do relay. Em teste local dá para apontar para outro relay com -PrelayUrl=...
val relayUrl = (findProperty("relayUrl") as String?) ?: "wss://lecodaro.com/muse-wpp/tunnel"
val publicBase = (findProperty("publicBase") as String?) ?: "https://lecodaro.com/muse-wpp/mcp/"
val siteBase = (findProperty("siteBase") as String?) ?: "https://lecodaro.com/muse-wpp/"

// Assinatura: lida de um arquivo FORA do repositório (veja README).
val signingFile = System.getenv("MUSEWPP_SIGNING")
    ?: "${System.getProperty("user.home")}/.secrets/muse-wpp/keystore.properties"
val signingProps = Properties().apply {
    val f = file(signingFile)
    if (f.exists()) f.inputStream().use { load(it) }
}

android {
    namespace = "com.lecodaro.musewpp"
    compileSdk = 35

    defaultConfig {
        applicationId = "com.lecodaro.musewpp"
        minSdk = 26
        targetSdk = 35
        versionCode = appVersionCode
        versionName = appVersionName
        buildConfigField("String", "RELAY_URL", "\"$relayUrl\"")
        buildConfigField("String", "PUBLIC_BASE", "\"$publicBase\"")
        buildConfigField("String", "SITE_BASE", "\"$siteBase\"")
        ndk { abiFilters += listOf("arm64-v8a", "armeabi-v7a") }
    }

    signingConfigs {
        if (signingProps.getProperty("storeFile") != null) {
            create("release") {
                storeFile = file(signingProps.getProperty("storeFile"))
                storePassword = signingProps.getProperty("storePassword")
                keyAlias = signingProps.getProperty("keyAlias")
                keyPassword = signingProps.getProperty("keyPassword")
            }
        }
    }

    buildTypes {
        release {
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"), "proguard-rules.pro")
            signingConfig = signingConfigs.findByName("release")
        }
        debug {
            applicationIdSuffix = ".debug"
            // no emulador x86_64 a biblioteca de teste inclui x86_64
            ndk { abiFilters += listOf("x86_64") }
        }
    }

    buildFeatures {
        compose = true
        buildConfig = true
    }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    kotlinOptions { jvmTarget = "17" }
    packaging {
        jniLibs { useLegacyPackaging = true }
    }
}

dependencies {
    implementation(files("libs/musewpp.aar"))
    implementation("androidx.core:core-ktx:1.15.0")
    implementation("androidx.activity:activity-compose:1.9.3")
    implementation("androidx.lifecycle:lifecycle-runtime-compose:2.8.7")
    implementation(platform("androidx.compose:compose-bom:2024.12.01"))
    implementation("androidx.compose.ui:ui")
    implementation("androidx.compose.material3:material3")
    implementation("androidx.compose.ui:ui-tooling-preview")
    debugImplementation("androidx.compose.ui:ui-tooling")
}
