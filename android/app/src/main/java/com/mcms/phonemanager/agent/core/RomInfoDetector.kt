package com.mcms.phonemanager.agent.core

import android.os.Build

/**
 * Zero-permission OEM ROM / OS detector with process-level caching.
 *
 * Identifies canonical `osName`, concise `osVersion`, and full `osBuild` across mainstream
 * Android OEM skins (HyperOS, MIUI, HarmonyOS, EMUI, MagicOS, ColorOS, RealmeUI, OxygenOS,
 * OriginOS, FuntouchOS, OneUI, Flyme, MyOS, RedMagicOS, ZUI) with graceful fallback to "Android".
 */
object RomInfoDetector {

    data class RomInfo(
        val osName: String,
        val osVersion: String,
        val osBuild: String
    ) {
        fun displayShort(): String {
            val v = osVersion.trim()
            return if (v.isNotEmpty()) "$osName $v" else osName
        }
    }

    @Volatile
    private var cached: RomInfo? = null

    private val systemPropGetMethod by lazy {
        try {
            Class.forName("android.os.SystemProperties")
                .getMethod("get", String::class.java, String::class.java)
        } catch (_: Throwable) {
            null
        }
    }

    fun detect(): RomInfo {
        cached?.let { return it }
        val info = detectFromProperties(
            propReader = ::readSystemProperty,
            brand = Build.BRAND ?: "",
            manufacturer = Build.MANUFACTURER ?: "",
            release = Build.VERSION.RELEASE ?: "",
            display = Build.DISPLAY ?: "",
            semPlatformInt = readSemPlatformInt(),
            harmonyOsBrand = readHuaweiOsBrand()
        )
        cached = info
        return info
    }

    internal fun clearCacheForTest() {
        cached = null
    }

    private fun readSystemProperty(key: String): String {
        return try {
            val method = systemPropGetMethod ?: return ""
            (method.invoke(null, key, "") as? String)?.trim().orEmpty()
        } catch (_: Throwable) {
            ""
        }
    }

    private fun readSemPlatformInt(): Int {
        return try {
            val field = Build.VERSION::class.java.getDeclaredField("SEM_PLATFORM_INT")
            field.isAccessible = true
            field.getInt(null)
        } catch (_: Throwable) {
            0
        }
    }

    private fun readHuaweiOsBrand(): String {
        return try {
            val cls = Class.forName("com.huawei.system.BuildEx")
            val m = cls.getMethod("getOsBrand")
            (m.invoke(null) as? String)?.trim().orEmpty()
        } catch (_: Throwable) {
            ""
        }
    }

    /**
     * Pure deterministic ROM classifier for 100% JVM unit-test coverage.
     */
    fun detectFromProperties(
        propReader: (String) -> String,
        brand: String = "",
        manufacturer: String = "",
        release: String = "",
        display: String = "",
        semPlatformInt: Int = 0,
        harmonyOsBrand: String = ""
    ): RomInfo {
        fun prop(key: String): String = try {
            propReader(key).trim()
        } catch (_: Throwable) {
            ""
        }

        val brandLower = brand.trim().lowercase()
        val mfgLower = manufacturer.trim().lowercase()
        val displayId = prop("ro.build.display.id").ifBlank { display.trim() }
        val incremental = prop("ro.build.version.incremental")

        // 1. HyperOS (MUST precede MIUI because HyperOS devices often retain legacy ro.miui.* props)
        val miOsName = prop("ro.mi.os.version.name")
        val miOsInc = prop("ro.mi.os.version.incremental")
        val miuiName = prop("ro.miui.ui.version.name")
        val isXiaomiFamily = brandLower in setOf("xiaomi", "redmi", "poco", "blackshark") ||
            mfgLower in setOf("xiaomi", "redmi", "poco", "blackshark")
        val isIncrementalHyperOs = Regex("^OS\\d+\\.", RegexOption.IGNORE_CASE).containsMatchIn(incremental)
        if (miOsName.isNotEmpty() ||
            miOsInc.isNotEmpty() ||
            miuiName.equals("V816", ignoreCase = true) ||
            (isIncrementalHyperOs && (isXiaomiFamily || miuiName.isNotEmpty()))
        ) {
            val ver = extractHyperOsVersion(miOsName, miOsInc, incremental, miuiName)
            val build = miOsInc.ifBlank { incremental.ifBlank { displayId } }
            return RomInfo("HyperOS", ver, build)
        }

        // 2. MIUI
        val miuiCode = prop("ro.miui.ui.version.code")
        if (miuiName.isNotEmpty() || miuiCode.isNotEmpty()) {
            val ver = extractMiuiVersion(miuiName)
            val build = incremental.ifBlank { displayId }
            return RomInfo("MIUI", ver, build)
        }

        // 3. HarmonyOS (MUST precede EMUI because HarmonyOS devices still expose ro.build.version.emui)
        val harmonyPlatform = prop("hw_sc.build.platform.version")
        val ohosDeviceType = prop("ro.build.ohos.devicetype")
        val harmonyVerProp = prop("ro.build.version.harmony")
        if (harmonyPlatform.isNotEmpty() ||
            ohosDeviceType.isNotEmpty() ||
            harmonyVerProp.isNotEmpty() ||
            harmonyOsBrand.equals("harmony", ignoreCase = true)
        ) {
            val raw = harmonyPlatform.ifBlank { harmonyVerProp.ifBlank { prop("ro.comp.hl.product_base_version") } }
            val ver = extractMajorMinor(raw, keepZeroMinor = true)
            val build = displayId.ifBlank { raw }
            return RomInfo("HarmonyOS", ver, build)
        }

        // 4. MagicOS (Honor - MUST precede EMUI because Honor ROMs may retain EmotionUI/MagicUI props)
        val magicVer = prop("ro.build.version.magic")
        val mscMagicVer = prop("msc.config.magic.version")
        val emuiVer = prop("ro.build.version.emui")
        if (magicVer.isNotEmpty() ||
            mscMagicVer.isNotEmpty() ||
            emuiVer.contains("Magic", ignoreCase = true) ||
            displayId.contains("MagicOS", ignoreCase = true) ||
            displayId.contains("MagicUI", ignoreCase = true)
        ) {
            val raw = magicVer.ifBlank {
                mscMagicVer.ifBlank {
                    if (emuiVer.contains("Magic", ignoreCase = true)) emuiVer else displayId
                }
            }
            val ver = extractMajorMinor(raw, keepZeroMinor = true)
            val build = displayId.ifBlank { magicVer.ifBlank { mscMagicVer } }
            return RomInfo("MagicOS", ver, build)
        }

        // 5. EMUI (Huawei)
        if (emuiVer.isNotEmpty()) {
            val ver = extractMajorMinor(emuiVer, keepZeroMinor = true)
            val build = displayId.ifBlank { emuiVer }
            return RomInfo("EMUI", ver, build)
        }

        // 6. RealmeUI / OxygenOS / ColorOS (Oplus family)
        val realmeUiVer = prop("ro.build.version.realmeui")
        val oxygenVer = prop("ro.oxygen.version")
        val oplusRom = prop("ro.build.version.oplusrom")
        val oppoRom = prop("ro.build.version.opporom")
        val romVer = prop("ro.rom.version")
        val otaVer = prop("ro.build.version.ota")
        val isRealme = brandLower.contains("realme") || mfgLower.contains("realme")
        val isOnePlus = brandLower.contains("oneplus") || mfgLower.contains("oneplus")

        if (realmeUiVer.isNotEmpty() || (isRealme && (oplusRom.isNotEmpty() || oppoRom.isNotEmpty()))) {
            val raw = realmeUiVer.ifBlank { oplusRom.ifBlank { oppoRom } }
            val ver = extractMajorMinor(raw, keepZeroMinor = realmeUiVer.isNotEmpty())
            val build = displayId.ifBlank { otaVer.ifBlank { raw } }
            return RomInfo("RealmeUI", ver, build)
        }

        if (oxygenVer.isNotEmpty() ||
            romVer.contains("Oxygen", ignoreCase = true) ||
            (isOnePlus && displayId.contains("Oxygen", ignoreCase = true))
        ) {
            val raw = oxygenVer.ifBlank { if (romVer.contains("Oxygen", ignoreCase = true)) romVer else displayId }
            val ver = extractMajorMinor(raw, keepZeroMinor = false)
            val build = displayId.ifBlank { oxygenVer.ifBlank { romVer } }
            return RomInfo("OxygenOS", ver, build)
        }

        if (oplusRom.isNotEmpty() || oppoRom.isNotEmpty()) {
            val raw = oplusRom.ifBlank { oppoRom }
            val ver = extractMajorMinor(raw, keepZeroMinor = false)
            val build = displayId.ifBlank { otaVer.ifBlank { raw } }
            return RomInfo("ColorOS", ver, build)
        }

        // 7. OriginOS / FuntouchOS (vivo / iQOO)
        val vivoOsName = prop("ro.vivo.os.name")
        val vivoDisplayId = prop("ro.vivo.os.build.display.id")
        val vivoOsVer = prop("ro.vivo.os.version")
        val vivoProductVer = prop("ro.vivo.product.version")

        if (vivoDisplayId.contains("OriginOS", ignoreCase = true) ||
            vivoOsName.contains("OriginOS", ignoreCase = true) ||
            displayId.contains("OriginOS", ignoreCase = true)
        ) {
            val source = when {
                vivoDisplayId.contains("OriginOS", ignoreCase = true) -> vivoDisplayId
                vivoOsName.contains("OriginOS", ignoreCase = true) -> vivoOsName
                else -> displayId
            }
            val ver = extractOriginOsVersion(source, vivoOsVer)
            val build = vivoProductVer.ifBlank { vivoDisplayId.ifBlank { displayId } }
            return RomInfo("OriginOS", ver, build)
        }

        if (vivoOsName.isNotEmpty() ||
            vivoOsVer.isNotEmpty() ||
            vivoDisplayId.contains("Funtouch", ignoreCase = true)
        ) {
            val ver = extractMajorMinor(vivoDisplayId.ifBlank { vivoOsVer }, keepZeroMinor = false)
                .ifBlank { extractMajorMinor(vivoOsVer, keepZeroMinor = false) }
            val build = vivoProductVer.ifBlank { vivoDisplayId.ifBlank { displayId } }
            return RomInfo("FuntouchOS", ver, build)
        }

        // 8. OneUI (Samsung)
        val oneUiProp = prop("ro.build.version.oneui")
        if (oneUiProp.isNotEmpty() || semPlatformInt >= 100_000) {
            val ver = extractOneUiVersion(oneUiProp, semPlatformInt)
            val build = displayId.ifBlank { incremental }
            return RomInfo("OneUI", ver, build)
        }

        // 9. Flyme (Meizu)
        val flymeId = prop("ro.flyme.version.id")
        if (flymeId.isNotEmpty() ||
            displayId.contains("Flyme", ignoreCase = true) ||
            display.contains("Flyme", ignoreCase = true)
        ) {
            val raw = flymeId.ifBlank { displayId.ifBlank { display } }
            val afterFlyme = Regex("Flyme\\s*([\\d]+(?:\\.[\\d]+)?)", RegexOption.IGNORE_CASE)
                .find(raw)?.groupValues?.getOrNull(1)
            val ver = if (!afterFlyme.isNullOrBlank()) {
                trimTrailingZeroIfInt(afterFlyme, keepZeroMinor = false)
            } else {
                extractMajorMinor(raw, keepZeroMinor = false)
            }
            val build = displayId.ifBlank { flymeId }
            return RomInfo("Flyme", ver, build)
        }

        // 10. RedMagicOS (Nubia / RedMagic)
        val nubiaRomName = prop("ro.build.nubia.rom.name")
        val nubiaRomCode = prop("ro.build.nubia.rom.code")
        val genericRomId = prop("ro.build.rom.id")
        val isRedMagic = nubiaRomName.contains("RedMagic", ignoreCase = true) ||
            genericRomId.contains("RedMagic", ignoreCase = true) ||
            displayId.contains("RedMagic", ignoreCase = true) ||
            brandLower.contains("redmagic") ||
            (brandLower.contains("nubia") && nubiaRomCode.isNotEmpty() && !displayId.contains("MyOS", ignoreCase = true))
        if (isRedMagic) {
            val ver = extractMajorMinor(
                nubiaRomCode.ifBlank { displayId.ifBlank { genericRomId } },
                keepZeroMinor = true
            )
            val build = displayId.ifBlank { genericRomId.ifBlank { nubiaRomCode } }
            return RomInfo("RedMagicOS", ver, build)
        }

        // 11. MyOS (ZTE / Nubia)
        val zteOsVer = prop("ro.vendor.zte.os.version")
        val mifavorVer = prop("ro.build.MiFavor_version")
        if (displayId.contains("MyOS", ignoreCase = true) ||
            genericRomId.contains("MyOS", ignoreCase = true) ||
            zteOsVer.isNotEmpty() ||
            mifavorVer.isNotEmpty()
        ) {
            val raw = when {
                zteOsVer.isNotEmpty() -> zteOsVer
                displayId.contains("MyOS", ignoreCase = true) -> displayId.substringAfter("MyOS", displayId)
                genericRomId.contains("MyOS", ignoreCase = true) -> genericRomId.substringAfter("MyOS", genericRomId)
                else -> mifavorVer
            }
            val ver = extractMajorMinor(raw, keepZeroMinor = false)
            val build = displayId.ifBlank { genericRomId.ifBlank { zteOsVer } }
            return RomInfo("MyOS", ver, build)
        }

        // 12. ZUI (Lenovo / Motorola China)
        val zuiVer = prop("ro.com.zui.version")
        val zuiStatus = prop("ro.zui.version.status")
        if (zuiVer.isNotEmpty() ||
            zuiStatus.isNotEmpty() ||
            displayId.contains("ZUI", ignoreCase = true)
        ) {
            val raw = zuiVer.ifBlank { displayId.substringAfter("ZUI", displayId) }
            val ver = extractMajorMinor(raw, keepZeroMinor = true)
            val build = displayId.ifBlank { zuiVer }
            return RomInfo("ZUI", ver, build)
        }

        // 13. Fallback: Stock / AOSP Android
        return RomInfo(
            osName = "Android",
            osVersion = release.trim(),
            osBuild = displayId
        )
    }

    private fun extractHyperOsVersion(
        miOsName: String,
        miOsInc: String,
        incremental: String,
        miuiName: String
    ): String {
        if (miOsName.isNotEmpty()) {
            val m = Regex("(\\d+(?:\\.\\d+)?)").find(miOsName)
            if (m != null) return m.groupValues[1]
        }
        for (src in arrayOf(miOsInc, incremental)) {
            if (src.isEmpty()) continue
            val m = Regex("OS(\\d+\\.\\d+)", RegexOption.IGNORE_CASE).find(src)
                ?: Regex("(\\d+\\.\\d+)").find(src)
            if (m != null) return m.groupValues[1]
        }
        if (miuiName.equals("V816", ignoreCase = true)) return "1.0"
        return ""
    }

    private fun extractMiuiVersion(raw: String): String {
        val cleaned = raw.trim().removePrefix("V").removePrefix("v")
        if (cleaned.isEmpty()) return ""
        // Dotted form like "14.0" or "12.5"
        if (cleaned.contains('.')) {
            return extractMajorMinor(cleaned, keepZeroMinor = false)
        }
        val num = cleaned.toIntOrNull() ?: return extractMajorMinor(cleaned, keepZeroMinor = false)
        // Standard MIUI 3-digit codes: V140 -> 14, V130 -> 13, V125 -> 12.5, V120 -> 12
        return if (num >= 100) {
            val major = num / 10
            val minor = num % 10
            if (minor == 0) "$major" else "$major.$minor"
        } else {
            "$num"
        }
    }

    private fun extractOriginOsVersion(source: String, fallbackProp: String): String {
        val numAfter = Regex("OriginOS\\s*[_-]?\\s*(\\d+(?:\\.\\d+)?)", RegexOption.IGNORE_CASE)
            .find(source)?.groupValues?.getOrNull(1)
        if (!numAfter.isNullOrBlank()) {
            return trimTrailingZeroIfInt(numAfter, keepZeroMinor = false)
        }
        val namedAfter = Regex("OriginOS\\s+([A-Za-z]+)", RegexOption.IGNORE_CASE)
            .find(source)?.groupValues?.getOrNull(1)
        if (!namedAfter.isNullOrBlank()) {
            return namedAfter
        }
        return extractMajorMinor(fallbackProp, keepZeroMinor = false)
    }

    private fun extractOneUiVersion(oneUiProp: String, semPlatformInt: Int): String {
        if (oneUiProp.isNotEmpty()) {
            if (oneUiProp.contains('.')) {
                return extractMajorMinor(oneUiProp, keepZeroMinor = true)
            }
            val code = oneUiProp.toIntOrNull()
            if (code != null && code >= 10_000) {
                val major = code / 10_000
                val minor = (code % 10_000) / 100
                return "$major.$minor"
            }
            val m = extractMajorMinor(oneUiProp, keepZeroMinor = true)
            if (m.isNotEmpty()) return m
        }
        if (semPlatformInt >= 100_000) {
            val adjusted = semPlatformInt - 90_000
            val major = adjusted / 10_000
            val minor = (adjusted % 10_000) / 100
            return "$major.$minor"
        }
        return ""
    }

    private fun extractMajorMinor(raw: String, keepZeroMinor: Boolean): String {
        val m = Regex("(\\d+)(?:\\.(\\d+))?").find(raw) ?: return ""
        val major = m.groupValues[1]
        val minor = m.groupValues.getOrNull(2).orEmpty()
        if (minor.isEmpty()) return major
        return if (!keepZeroMinor && minor == "0") major else "$major.$minor"
    }

    private fun trimTrailingZeroIfInt(ver: String, keepZeroMinor: Boolean): String {
        if (!keepZeroMinor && ver.endsWith(".0")) {
            return ver.removeSuffix(".0")
        }
        return ver
    }
}
