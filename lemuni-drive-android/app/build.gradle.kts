import java.util.Base64
import org.jetbrains.kotlin.gradle.dsl.JvmTarget

plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
    id("org.jetbrains.kotlin.plugin.compose")
    id("org.jetbrains.kotlin.plugin.serialization")
}

// 内核绑定层 AAR（gomobile 生成，docs/spec.md §14.3）。产物不进 git，先在仓库根目录运行：
//   scripts/build-mobile-android.sh        → dist/mobile/android/LemuniDriveCore.aar
// 也可以用 -Plemuni.coreAar=<路径> 指定别处编好的 AAR。
val repoRoot = rootProject.projectDir.resolve("..").normalize()
val coreAar = (findProperty("lemuni.coreAar") as String?)?.let { file(it) }
    ?: repoRoot.resolve("dist/mobile/android/LemuniDriveCore.aar")

// 正式签名（release.yml 推 v* 标签时）：只从环境变量读。没有正式密钥时 release 构建直接失败，绝不回退调试签名
// （发布包换签名后用户无法覆盖升级）；本机开发只构建 debug。
//   LEMUNI_ANDROID_KEYSTORE_BASE64（keystore 的 base64）、LEMUNI_ANDROID_KEYSTORE_PASSWORD、
//   LEMUNI_ANDROID_KEY_ALIAS、LEMUNI_ANDROID_KEY_PASSWORD（缺省同 keystore 口令）
data class ReleaseKey(val file: File, val storePassword: String, val alias: String, val keyPassword: String)
val releaseKey: ReleaseKey? = run {
    val b64 = System.getenv("LEMUNI_ANDROID_KEYSTORE_BASE64")?.trim()?.takeIf { it.isNotEmpty() } ?: return@run null
    if (System.getenv("LEMUNI_ANDROID_KEYSTORE_PASSWORD").isNullOrEmpty() || System.getenv("LEMUNI_ANDROID_KEY_ALIAS").isNullOrEmpty()) return@run null
    val out = layout.buildDirectory.file("tmp/signing/release.keystore").get().asFile
    out.parentFile.mkdirs()
    out.writeBytes(Base64.getMimeDecoder().decode(b64))
    val storePw = System.getenv("LEMUNI_ANDROID_KEYSTORE_PASSWORD").orEmpty()
    ReleaseKey(
        out, storePw,
        System.getenv("LEMUNI_ANDROID_KEY_ALIAS").orEmpty(),
        System.getenv("LEMUNI_ANDROID_KEY_PASSWORD")?.takeIf { it.isNotEmpty() } ?: storePw,
    )
}

android {
    namespace = "cn.lemonit.lemunidrive"
    compileSdk = 36

    signingConfigs {
        if (releaseKey != null) {
            create("release") {
                storeFile = releaseKey.file
                storePassword = releaseKey.storePassword
                keyAlias = releaseKey.alias
                keyPassword = releaseKey.keyPassword
            }
        }
    }

    defaultConfig {
        applicationId = "cn.lemonit.lemunidrive"
        minSdk = 26
        targetSdk = 36
        // 发布时由工作流传入：版本号取标签（去掉 v），versionCode 取运行序号（每次递增，手机才能覆盖升级）
        versionCode = System.getenv("LEMUNI_ANDROID_VERSION_CODE")?.toIntOrNull() ?: 1
        versionName = System.getenv("LEMUNI_ANDROID_VERSION_NAME")?.takeIf { it.isNotBlank() } ?: "0.1.0"
        ndk { abiFilters += listOf("arm64-v8a", "armeabi-v7a", "x86_64") }
    }

    buildTypes {
        release {
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"), "proguard-rules.pro")
            signingConfig = signingConfigs.findByName("release")
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    buildFeatures {
        compose = true
        buildConfig = true
    }

    androidResources {
        // Android 13 起可在系统设置里按应用选择语言（中文 / English）
        generateLocaleConfig = true
    }

    packaging {
        resources.excludes += setOf("/META-INF/{AL2.0,LGPL2.1}", "/META-INF/versions/9/OSGI-INF/MANIFEST.MF")
        // gomobile 的 libgojni.so 已经剥过符号
        jniLibs.keepDebugSymbols += "**/libgojni.so"
    }

    testOptions {
        unitTests.isReturnDefaultValues = true
        // 界面截图测试（Robolectric + Roborazzi，JVM 上离屏渲染 Compose，不开模拟器）要读资源
        unitTests.isIncludeAndroidResources = true
        unitTests.all { test ->
            // 截图测试每次都重新生成 PNG（app/build/outputs/roborazzi/）
            test.systemProperty("roborazzi.test.record", findProperty("roborazzi.record")?.toString() ?: "true")
            test.maxHeapSize = "3g"
        }
    }

    lint {
        abortOnError = false
        checkReleaseBuilds = false
    }
}

kotlin {
    compilerOptions {
        jvmTarget.set(JvmTarget.JVM_17)
    }
}

// 要打 release 包（APK / AAB）却没有正式签名密钥时直接失败
gradle.taskGraph.whenReady {
    val wantsRelease = allTasks.any { t ->
        t.project == project && Regex("^(assemble|bundle|package|sign)Release.*").matches(t.name)
    }
    if (wantsRelease && releaseKey == null) {
        throw GradleException(
            "发布版本必须用正式证书签名：缺少 LEMUNI_ANDROID_KEYSTORE_BASE64 / LEMUNI_ANDROID_KEYSTORE_PASSWORD / LEMUNI_ANDROID_KEY_ALIAS",
        )
    }
}

tasks.named("preBuild") {
    doFirst {
        require(coreAar.isFile) {
            "找不到内核绑定层 AAR：$coreAar\n请先在仓库根目录运行 scripts/build-mobile-android.sh，或用 -Plemuni.coreAar=<路径> 指定"
        }
    }
}

dependencies {
    implementation(files(coreAar))

    val composeBom = platform("androidx.compose:compose-bom:2025.04.01")
    implementation(composeBom)
    implementation("androidx.compose.ui:ui")
    implementation("androidx.compose.ui:ui-tooling-preview")
    implementation("androidx.compose.foundation:foundation")
    implementation("androidx.compose.material3:material3")
    implementation("androidx.compose.material3:material3-window-size-class")
    implementation("androidx.compose.material:material-icons-extended")
    debugImplementation("androidx.compose.ui:ui-tooling")

    implementation("androidx.core:core-ktx:1.15.0")
    implementation("androidx.activity:activity-compose:1.10.1")
    implementation("androidx.lifecycle:lifecycle-runtime-compose:2.8.7")
    implementation("androidx.lifecycle:lifecycle-viewmodel-compose:2.8.7")
    implementation("androidx.lifecycle:lifecycle-process:2.8.7")

    implementation("org.jetbrains.kotlinx:kotlinx-coroutines-android:1.10.2")
    implementation("org.jetbrains.kotlinx:kotlinx-serialization-json:1.8.1")

    // 在线播放（docs/spec.md §15.6）：ExoPlayer 播原文件（Range）与网盘转码 HLS，PlayerView 只用来出画面
    val media3 = "1.8.0"
    implementation("androidx.media3:media3-exoplayer:$media3")
    implementation("androidx.media3:media3-exoplayer-hls:$media3")
    implementation("androidx.media3:media3-ui:$media3")

    // 二维码生成（扫码登录对话框、两步验证绑定）：ZXing core，纯 Java
    implementation("com.google.zxing:core:3.5.3")

    testImplementation("junit:junit:4.13.2")
    // 界面截图测试：JVM 上用 Robolectric 渲染 Compose，Roborazzi 存 PNG（自测页，见 README「截图自测」）
    testImplementation(composeBom)
    testImplementation("androidx.compose.ui:ui-test-junit4")
    debugImplementation("androidx.compose.ui:ui-test-manifest")
    testImplementation("org.robolectric:robolectric:4.14.1")
    testImplementation("io.github.takahirom.roborazzi:roborazzi:1.43.0")
    testImplementation("io.github.takahirom.roborazzi:roborazzi-compose:1.43.0")
    testImplementation("io.github.takahirom.roborazzi:roborazzi-junit-rule:1.43.0")
    testImplementation("org.jetbrains.kotlinx:kotlinx-coroutines-test:1.10.2")
}
