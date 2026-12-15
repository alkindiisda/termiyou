plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

android {
    namespace = "app.termiyou"
    compileSdk = 34
    defaultConfig {
        applicationId = "app.termiyou"
        minSdk = 24
        targetSdk = 34
        versionCode = 1
        versionName = "1.0"
    }
    buildTypes { release { isMinifyEnabled = false } }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    kotlinOptions { jvmTarget = "17" }
}

dependencies {
    // Built by: gomobile bind -target=android -androidapi 24 -o android/app/libs/termiyou.aar ./mobile
    implementation(files("libs/termiyou.aar"))
    implementation("androidx.biometric:biometric:1.1.0")
    implementation("androidx.fragment:fragment-ktx:1.9.1")
    // QR scanner for joining a synced vault (opens only when Scan code is tapped).
    implementation("com.journeyapps:zxing-android-embedded:4.3.0")
}
