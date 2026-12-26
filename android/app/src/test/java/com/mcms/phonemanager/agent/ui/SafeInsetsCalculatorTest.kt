package com.mcms.phonemanager.agent.ui

import org.junit.Assert.assertEquals
import org.junit.Test

class SafeInsetsCalculatorTest {

    @Test
    fun topCutoutTallerThanStatusBar_usesCutoutAndAddsBreathingRoom() {
        val result = SafeInsetsCalculator.compute(
            systemBarTop = 84,
            cutoutTop = 126,
            systemBarBottom = 60,
            imeBottom = 0,
            cutoutBottom = 0,
            systemBarLeft = 0,
            cutoutLeft = 0,
            systemBarRight = 0,
            cutoutRight = 0,
            fallbackStatusBarTop = 84,
            extraHorizontalPx = 60,
            extraTopPx = 60,
            extraBottomPx = 84
        )
        assertEquals(60, result.left)
        assertEquals(186, result.top)
        assertEquals(60, result.right)
        assertEquals(144, result.bottom)
    }

    @Test
    fun keyboardOpen_expandsBottomPaddingBeyondGestureBar() {
        val result = SafeInsetsCalculator.compute(
            systemBarTop = 96,
            cutoutTop = 96,
            systemBarBottom = 48,
            imeBottom = 820,
            cutoutBottom = 0,
            systemBarLeft = 0,
            cutoutLeft = 0,
            systemBarRight = 0,
            cutoutRight = 0,
            fallbackStatusBarTop = 96,
            extraHorizontalPx = 60,
            extraTopPx = 60,
            extraBottomPx = 84
        )
        assertEquals(156, result.top)
        assertEquals(904, result.bottom)
    }

    @Test
    fun landscapeSideCameraCutout_protectsHorizontalEdges() {
        val result = SafeInsetsCalculator.compute(
            systemBarTop = 72,
            cutoutTop = 0,
            systemBarBottom = 48,
            imeBottom = 0,
            cutoutBottom = 0,
            systemBarLeft = 0,
            cutoutLeft = 112,
            systemBarRight = 48,
            cutoutRight = 0,
            fallbackStatusBarTop = 72,
            extraHorizontalPx = 60,
            extraTopPx = 60,
            extraBottomPx = 84
        )
        assertEquals(172, result.left)
        assertEquals(108, result.right)
        assertEquals(132, result.top)
        assertEquals(132, result.bottom)
    }

    @Test
    fun oemMissingTopInset_fallsBackToStatusBarHeight() {
        val result = SafeInsetsCalculator.compute(
            systemBarTop = 0,
            cutoutTop = 0,
            systemBarBottom = 0,
            imeBottom = 0,
            cutoutBottom = 0,
            systemBarLeft = 0,
            cutoutLeft = 0,
            systemBarRight = 0,
            cutoutRight = 0,
            fallbackStatusBarTop = 90,
            extraHorizontalPx = 60,
            extraTopPx = 60,
            extraBottomPx = 84
        )
        assertEquals(150, result.top)
        assertEquals(84, result.bottom)
    }
}
