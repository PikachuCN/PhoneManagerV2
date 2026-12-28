package com.mcms.phonemanager.agent.ime

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import kotlin.random.Random

class ImeChunkSplitterTest {

    private fun assertNoBrokenSurrogates(chunkText: String) {
        var i = 0
        while (i < chunkText.length) {
            val c = chunkText[i]
            if (Character.isHighSurrogate(c)) {
                assertTrue(
                    "Orphan high surrogate at index $i in '$chunkText'",
                    i + 1 < chunkText.length && Character.isLowSurrogate(chunkText[i + 1])
                )
                i += 2
            } else {
                assertFalse(
                    "Orphan low surrogate at index $i in '$chunkText'",
                    Character.isLowSurrogate(c)
                )
                i += 1
            }
        }
    }

    @Test
    fun `empty text returns empty chunk list`() {
        assertTrue(ImeChunkSplitter.split("").isEmpty())
    }

    @Test
    fun `splits Chinese text into natural 1 to 4 code point composing chunks losslessly`() {
        val text = "今天下午三点在会议室同步业务手机矩阵管理进度"
        val chunks = ImeChunkSplitter.split(text, Random(42))

        assertTrue(chunks.size >= 6)
        assertEquals(text, chunks.joinToString("") { it.text })
        for (chunk in chunks) {
            val cpCount = chunk.text.codePointCount(0, chunk.text.length)
            assertTrue("Expected 1..4 Chinese chars, got $cpCount in '${chunk.text}'", cpCount in 1..4)
            assertTrue(chunk.useComposing)
            assertTrue(chunk.composingDelayMs in ImeChunkSplitter.MIN_COMPOSING_DELAY_MS..ImeChunkSplitter.MAX_COMPOSING_DELAY_MS)
            assertTrue(chunk.interChunkDelayMs in ImeChunkSplitter.MIN_INTER_CHUNK_DELAY_MS..ImeChunkSplitter.MAX_INTER_CHUNK_DELAY_MS)
        }
    }

    @Test
    fun `splits mixed Chinese, English, URL, punctuation, and multiline text cleanly`() {
        val text = "你好，PhoneManager v2.1！\n请访问 https://example.com/promo_2026?id=9988 完成签到。"
        val chunks = ImeChunkSplitter.split(text, Random(1234))

        assertEquals(text, chunks.joinToString("") { it.text })
        assertTrue("Newline should be isolated as its own chunk", chunks.any { it.text == "\n" && !it.useComposing })
        assertTrue("Chinese comma should be isolated", chunks.any { it.text == "，" && !it.useComposing })
        assertTrue("Chinese period should be isolated", chunks.any { it.text == "。" && !it.useComposing })

        // Verify long word "PhoneManager" is sliced into shorter human chunks rather than a single giant block
        assertFalse(chunks.any { it.text == "PhoneManager" })

        for (chunk in chunks) {
            assertNoBrokenSurrogates(chunk.text)
            assertTrue(chunk.composingDelayMs in 25L..65L)
            assertTrue(chunk.interChunkDelayMs in 35L..115L)
        }
    }

    @Test
    fun `preserves UTF-16 Emoji surrogate pairs, skin tones, flags, and ZWJ sequences intact`() {
        val text = "恭喜发财😀🎉🚀👍🏽🇨🇳👨‍👩‍👧‍👦你好世界🔥"
        for (seed in 1..20) {
            val chunks = ImeChunkSplitter.split(text, Random(seed))
            assertEquals(text, chunks.joinToString("") { it.text })
            for (chunk in chunks) {
                assertNoBrokenSurrogates(chunk.text)
                assertTrue(chunk.composingDelayMs in 25L..65L)
                assertTrue(chunk.interChunkDelayMs in 35L..115L)
            }
            assertTrue("Flag emoji should stay intact", chunks.any { it.text == "🇨🇳" })
            assertTrue("Skin-tone emoji should stay intact", chunks.any { it.text == "👍🏽" })
            assertTrue("ZWJ family emoji should stay intact", chunks.any { it.text == "👨‍👩‍👧‍👦" })
        }
    }

    @Test
    fun `randomized human delays stay strictly within 25-65ms and 35-115ms with natural variance`() {
        val text = "测试拟人防风控输入法随机抖动延迟边界与多样性表现，Hello World 2026！"
        val composingSet = HashSet<Long>()
        val interSet = HashSet<Long>()

        for (seed in 100..149) {
            val chunks = ImeChunkSplitter.split(text, Random(seed))
            assertEquals(text, chunks.joinToString("") { it.text })
            for (c in chunks) {
                assertTrue(
                    "composingDelayMs=${c.composingDelayMs} out of 25..65",
                    c.composingDelayMs in 25L..65L
                )
                assertTrue(
                    "interChunkDelayMs=${c.interChunkDelayMs} out of 35..115",
                    c.interChunkDelayMs in 35L..115L
                )
                composingSet.add(c.composingDelayMs)
                interSet.add(c.interChunkDelayMs)
            }
        }
        assertTrue("Expected varied composing delays", composingSet.size > 10)
        assertTrue("Expected varied inter-chunk delays", interSet.size > 20)
    }
}
