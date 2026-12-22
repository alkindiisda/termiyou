plugins {
    id("com.android.application")
}

// The release version comes from the build scripts: -PtermiyouVersion=v1.2.3.
// versionCode is major*1000000 + minor*1000 + patch (1 for "dev" builds).
val termiyouVersion = (findProperty("termiyouVersion") as String?)?.removePrefix("v")?.ifBlank { null } ?: "0.0.0-dev"
val termiyouVersionCode = Regex("""^(\d+)\.(\d+)\.(\d+)""").find(termiyouVersion)?.destructured
    ?.let { (ma, mi, pa) -> ma.toInt() * 1_000_000 + mi.toInt() * 1_000 + pa.toInt() }
    ?.takeIf { it > 0 } ?: 1

android {
    namespace = "app.termiyou"
    compileSdk = 37
    defaultConfig {
        applicationId = "app.termiyou"
        minSdk = 24
        targetSdk = 34
        versionCode = termiyouVersionCode
        versionName = termiyouVersion
    }
    buildTypes { release { isMinifyEnabled = false } }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
}

dependencies {
    // Built by: gomobile bind -target=android -androidapi 24 -o android/app/libs/termiyou.aar ./mobile
    implementation(files("libs/termiyou.aar"))
    implementation("androidx.biometric:biometric:1.4.0")
    implementation("androidx.fragment:fragment-ktx:1.9.2")
    // QR scanner for joining a synced vault (opens only when Scan code is tapped).
    implementation("com.journeyapps:zxing-android-embedded:4.3.0")
}
