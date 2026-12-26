package com.mcms.phonemanager.agent.ui

/**
 * Computed content padding (in pixels) combining OS system bars, display cutout (front camera /
 * notch / punch-hole), IME keyboard inset, and visual breathing room margins.
 */
data class ContentPaddingPx(
    val left: Int,
    val top: Int,
    val right: Int,
    val bottom: Int
)

/**
 * Pure calculation helper for safe-area insets across Android 8 (API 26) through Android 15+ (API 35+).
 * Kept free of Android framework dependencies so every cutout/orientation/IME case can be unit tested.
 */
object SafeInsetsCalculator {

    fun compute(
        systemBarTop: Int,
        cutoutTop: Int,
        systemBarBottom: Int,
        imeBottom: Int,
        cutoutBottom: Int,
        systemBarLeft: Int,
        cutoutLeft: Int,
        systemBarRight: Int,
        cutoutRight: Int,
        fallbackStatusBarTop: Int,
        extraHorizontalPx: Int,
        extraTopPx: Int,
        extraBottomPx: Int
    ): ContentPaddingPx {
        val safeTop = maxOf(0, systemBarTop, cutoutTop, fallbackStatusBarTop)
        val safeBottom = maxOf(0, systemBarBottom, imeBottom, cutoutBottom)
        val safeLeft = maxOf(0, systemBarLeft, cutoutLeft)
        val safeRight = maxOf(0, systemBarRight, cutoutRight)
        return ContentPaddingPx(
            left = safeLeft + extraHorizontalPx.coerceAtLeast(0),
            top = safeTop + extraTopPx.coerceAtLeast(0),
            right = safeRight + extraHorizontalPx.coerceAtLeast(0),
            bottom = safeBottom + extraBottomPx.coerceAtLeast(0)
        )
    }
}
