package com.mcms.phonemanager.agent.core

import org.junit.Assert.assertEquals
import org.junit.Test

class RomInfoDetectorTest {

    private fun detect(
        props: Map<String, String> = emptyMap(),
        brand: String = "",
        manufacturer: String = "",
        release: String = "15",
        display: String = "",
        semPlatformInt: Int = 0,
        harmonyOsBrand: String = ""
    ): RomInfoDetector.RomInfo = RomInfoDetector.detectFromProperties(
        propReader = { key -> props[key].orEmpty() },
        brand = brand,
        manufacturer = manufacturer,
        release = release,
        display = display,
        semPlatformInt = semPlatformInt,
        harmonyOsBrand = harmonyOsBrand
    )

    @Test
    fun `detects HyperOS 2_0 and takes precedence over legacy MIUI V816`() {
        val info = detect(
            props = mapOf(
                "ro.mi.os.version.name" to "OS2.0",
                "ro.mi.os.version.incremental" to "OS2.0.5.0.VNCCNXM",
                "ro.miui.ui.version.name" to "V816"
            ),
            brand = "Xiaomi",
            manufacturer = "Xiaomi"
        )
        assertEquals("HyperOS", info.osName)
        assertEquals("2.0", info.osVersion)
        assertEquals("OS2.0.5.0.VNCCNXM", info.osBuild)
        assertEquals("HyperOS 2.0", info.displayShort())
    }

    @Test
    fun `detects HyperOS 1_0 from incremental or V816 fallback`() {
        val fromInc = detect(
            props = mapOf(
                "ro.build.version.incremental" to "OS1.0.24.0.UNCCNXM",
                "ro.miui.ui.version.name" to "V816"
            ),
            brand = "Redmi",
            manufacturer = "Xiaomi"
        )
        assertEquals("HyperOS", fromInc.osName)
        assertEquals("1.0", fromInc.osVersion)
        assertEquals("OS1.0.24.0.UNCCNXM", fromInc.osBuild)
    }

    @Test
    fun `detects MIUI 14, 13 and 12_5`() {
        val miui14 = detect(
            props = mapOf(
                "ro.miui.ui.version.name" to "V140",
                "ro.build.version.incremental" to "V14.0.8.0.TMNCNXM"
            ),
            brand = "Xiaomi"
        )
        assertEquals("MIUI", miui14.osName)
        assertEquals("14", miui14.osVersion)
        assertEquals("V14.0.8.0.TMNCNXM", miui14.osBuild)

        val miui13 = detect(props = mapOf("ro.miui.ui.version.name" to "V130"))
        assertEquals("MIUI", miui13.osName)
        assertEquals("13", miui13.osVersion)

        val miui125 = detect(props = mapOf("ro.miui.ui.version.name" to "V125"))
        assertEquals("MIUI", miui125.osName)
        assertEquals("12.5", miui125.osVersion)
    }

    @Test
    fun `detects HarmonyOS 4_2 and takes precedence over EMUI`() {
        val info = detect(
            props = mapOf(
                "hw_sc.build.platform.version" to "4.2.0",
                "ro.build.version.emui" to "EmotionUI_14.0.0",
                "ro.build.display.id" to "ALN-AL00 4.2.0.130(C00E128R4P2)"
            ),
            brand = "HUAWEI",
            manufacturer = "HUAWEI",
            harmonyOsBrand = "harmony"
        )
        assertEquals("HarmonyOS", info.osName)
        assertEquals("4.2", info.osVersion)
        assertEquals("ALN-AL00 4.2.0.130(C00E128R4P2)", info.osBuild)
    }

    @Test
    fun `detects EMUI 12_0`() {
        val info = detect(
            props = mapOf(
                "ro.build.version.emui" to "EmotionUI_12.0.0",
                "ro.build.display.id" to "ELS-AN00 12.0.0.220"
            ),
            brand = "HUAWEI"
        )
        assertEquals("EMUI", info.osName)
        assertEquals("12.0", info.osVersion)
        assertEquals("ELS-AN00 12.0.0.220", info.osBuild)
    }

    @Test
    fun `detects MagicOS 8_0 and takes precedence over legacy EMUI prop`() {
        val info = detect(
            props = mapOf(
                "ro.build.version.magic" to "8.0.0",
                "ro.build.version.emui" to "EmotionUI_14.0.0",
                "ro.build.display.id" to "BVL-AN16 8.0.0.156(C00E155R3P1)"
            ),
            brand = "HONOR"
        )
        assertEquals("MagicOS", info.osName)
        assertEquals("8.0", info.osVersion)

        val fromMsc = detect(
            props = mapOf("msc.config.magic.version" to "9.0"),
            brand = "HONOR"
        )
        assertEquals("MagicOS", fromMsc.osName)
        assertEquals("9.0", fromMsc.osVersion)
    }

    @Test
    fun `detects ColorOS 15 and 14_1`() {
        val color15 = detect(
            props = mapOf(
                "ro.build.version.oplusrom" to "V15.0.0",
                "ro.build.display.id" to "PKB110_15.0.0.401(CN01)"
            ),
            brand = "OPPO"
        )
        assertEquals("ColorOS", color15.osName)
        assertEquals("15", color15.osVersion)
        assertEquals("PKB110_15.0.0.401(CN01)", color15.osBuild)

        val color141 = detect(
            props = mapOf("ro.build.version.oplusrom" to "V14.1.0"),
            brand = "OnePlus"
        )
        assertEquals("ColorOS", color141.osName)
        assertEquals("14.1", color141.osVersion)
    }

    @Test
    fun `detects RealmeUI and OxygenOS accurately`() {
        val realme = detect(
            props = mapOf(
                "ro.build.version.realmeui" to "V5.0",
                "ro.build.version.oplusrom" to "V14.0.0",
                "ro.build.display.id" to "RMX3800_14.0.0.610"
            ),
            brand = "realme"
        )
        assertEquals("RealmeUI", realme.osName)
        assertEquals("5.0", realme.osVersion)

        val oxygen = detect(
            props = mapOf(
                "ro.oxygen.version" to "14.0.0.501(EX01)",
                "ro.build.version.oplusrom" to "V14.0.0",
                "ro.build.display.id" to "CPH2581_14.0.0.501(EX01)"
            ),
            brand = "OnePlus"
        )
        assertEquals("OxygenOS", oxygen.osName)
        assertEquals("14", oxygen.osVersion)
    }

    @Test
    fun `detects OriginOS 5 over FuntouchOS and FuntouchOS 14`() {
        val origin5 = detect(
            props = mapOf(
                "ro.vivo.os.name" to "Funtouch",
                "ro.vivo.os.build.display.id" to "OriginOS 5",
                "ro.vivo.os.version" to "15.0",
                "ro.vivo.product.version" to "PD2405_A_15.0.10.2.W10"
            ),
            brand = "vivo"
        )
        assertEquals("OriginOS", origin5.osName)
        assertEquals("5", origin5.osVersion)
        assertEquals("PD2405_A_15.0.10.2.W10", origin5.osBuild)

        val funtouch = detect(
            props = mapOf(
                "ro.vivo.os.name" to "Funtouch",
                "ro.vivo.os.build.display.id" to "Funtouch OS_14",
                "ro.vivo.os.version" to "14.0"
            ),
            brand = "vivo"
        )
        assertEquals("FuntouchOS", funtouch.osName)
        assertEquals("14", funtouch.osVersion)
    }

    @Test
    fun `detects OneUI 6_1 from property and 7_0 from SEM_PLATFORM_INT`() {
        val oneUi61 = detect(
            props = mapOf(
                "ro.build.version.oneui" to "60100",
                "ro.build.display.id" to "UP1A.231005.007.S9280ZCU2AXCA"
            ),
            brand = "samsung"
        )
        assertEquals("OneUI", oneUi61.osName)
        assertEquals("6.1", oneUi61.osVersion)

        val oneUi70 = detect(
            brand = "samsung",
            display = "AP3A.240905.015.S9380",
            semPlatformInt = 160_000
        )
        assertEquals("OneUI", oneUi70.osName)
        assertEquals("7.0", oneUi70.osVersion)
    }

    @Test
    fun `detects Flyme, RedMagicOS, MyOS, and ZUI`() {
        val flyme = detect(
            props = mapOf("ro.build.display.id" to "Flyme 10.5.0.0A"),
            brand = "meizu"
        )
        assertEquals("Flyme", flyme.osName)
        assertEquals("10.5", flyme.osVersion)

        val redMagic = detect(
            props = mapOf(
                "ro.build.nubia.rom.name" to "RedMagicOS",
                "ro.build.nubia.rom.code" to "V9.5",
                "ro.build.display.id" to "REDMAGIC OS 9.5.8"
            ),
            brand = "nubia"
        )
        assertEquals("RedMagicOS", redMagic.osName)
        assertEquals("9.5", redMagic.osVersion)

        val myOs = detect(
            props = mapOf(
                "ro.build.display.id" to "MyOS14.0.12_A2024",
                "ro.vendor.zte.os.version" to "14.0"
            ),
            brand = "ZTE"
        )
        assertEquals("MyOS", myOs.osName)
        assertEquals("14", myOs.osVersion)

        val zui = detect(
            props = mapOf(
                "ro.com.zui.version" to "16.0.123",
                "ro.build.display.id" to "ZUI 16.0.123 ST"
            ),
            brand = "Lenovo"
        )
        assertEquals("ZUI", zui.osName)
        assertEquals("16.0", zui.osVersion)
    }

    @Test
    fun `falls back gracefully to stock Android when no OEM ROM properties exist`() {
        val pixel = detect(
            brand = "google",
            manufacturer = "Google",
            release = "15",
            display = "AP3A.241005.015"
        )
        assertEquals("Android", pixel.osName)
        assertEquals("15", pixel.osVersion)
        assertEquals("AP3A.241005.015", pixel.osBuild)
        assertEquals("Android 15", pixel.displayShort())
    }
}
