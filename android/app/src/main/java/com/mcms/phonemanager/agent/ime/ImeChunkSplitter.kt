package com.mcms.phonemanager.agent.ime

import kotlin.random.Random

/**
 * Splits arbitrary Unicode text (Chinese, English, digits, punctuation, newlines, and UTF-16
 * surrogate-pair / ZWJ Emoji sequences) into natural human-like typing chunks with randomized
 * candidate-composing and inter-chunk cadence delays.
 */
object ImeChunkSplitter {

    const val MIN_COMPOSING_DELAY_MS = 25L
    const val MAX_COMPOSING_DELAY_MS = 65L
    const val MIN_INTER_CHUNK_DELAY_MS = 35L
    const val MAX_INTER_CHUNK_DELAY_MS = 115L

    data class InputChunk(
        val text: String,
        val useComposing: Boolean,
        val composingDelayMs: Long,
        val interChunkDelayMs: Long
    )

    private enum class GraphemeKind {
        CJK,
        LATIN_OR_DIGIT,
        WHITESPACE_OR_NEWLINE,
        EMOJI_OR_SUPPLEMENTARY,
        PUNCTUATION_OR_SYMBOL
    }

    private data class GraphemeUnit(
        val text: String,
        val kind: GraphemeKind
    )

    /**
     * Losslessly splits [text] into natural typing chunks.
     *
     * Guarantees:
     * - `split(text).joinToString("") { it.text } == text`
     * - Never splits a UTF-16 surrogate pair (`Character.isHighSurrogate` / `isLowSurrogate`)
     *   or Emoji modifier/ZWJ sequence.
     * - Chinese/CJK runs are grouped into 1..4 code points per chunk.
     * - Latin/digit runs are grouped by word or short 3..6 char slices.
     * - Punctuation, newlines, and Emoji are isolated cleanly.
     * - `composingDelayMs` in `25..65`, `interChunkDelayMs` in `35..115`.
     */
    fun split(text: String, random: Random = Random.Default): List<InputChunk> {
        if (text.isEmpty()) return emptyList()

        val units = tokenizeGraphemeUnits(text)
        val chunks = ArrayList<InputChunk>(units.size)
        var i = 0
        while (i < units.size) {
            val cur = units[i]
            when (cur.kind) {
                GraphemeKind.CJK -> {
                    val targetLen = random.nextInt(1, 5) // 1..4 CJK code points
                    val sb = StringBuilder()
                    var count = 0
                    while (i < units.size && units[i].kind == GraphemeKind.CJK && count < targetLen) {
                        sb.append(units[i].text)
                        i++
                        count++
                    }
                    chunks.add(buildChunk(sb.toString(), useComposing = true, random = random))
                }
                GraphemeKind.LATIN_OR_DIGIT -> {
                    // Collect whole contiguous word/token, then slice long tokens into natural 3..6 char chunks
                    val start = i
                    while (i < units.size && units[i].kind == GraphemeKind.LATIN_OR_DIGIT) {
                        i++
                    }
                    val tokenLen = i - start
                    if (tokenLen <= 7) {
                        val sb = StringBuilder(tokenLen)
                        for (k in start until i) sb.append(units[k].text)
                        chunks.add(buildChunk(sb.toString(), useComposing = true, random = random))
                    } else {
                        var cursor = start
                        while (cursor < i) {
                            val remain = i - cursor
                            val step = if (remain <= 6) remain else random.nextInt(3, 7) // 3..6 chars
                            val sb = StringBuilder(step)
                            for (k in cursor until (cursor + step)) sb.append(units[k].text)
                            chunks.add(buildChunk(sb.toString(), useComposing = true, random = random))
                            cursor += step
                        }
                    }
                }
                GraphemeKind.WHITESPACE_OR_NEWLINE -> {
                    // Emit newline separately; coalesce short horizontal spaces into a single chunk
                    if (cur.text == "\n" || cur.text == "\r\n" || cur.text == "\r") {
                        chunks.add(buildChunk(cur.text, useComposing = false, random = random))
                        i++
                    } else {
                        val sb = StringBuilder()
                        while (i < units.size &&
                            units[i].kind == GraphemeKind.WHITESPACE_OR_NEWLINE &&
                            units[i].text != "\n" && units[i].text != "\r\n" && units[i].text != "\r"
                        ) {
                            sb.append(units[i].text)
                            i++
                        }
                        chunks.add(buildChunk(sb.toString(), useComposing = false, random = random))
                    }
                }
                GraphemeKind.EMOJI_OR_SUPPLEMENTARY -> {
                    chunks.add(buildChunk(cur.text, useComposing = false, random = random))
                    i++
                }
                GraphemeKind.PUNCTUATION_OR_SYMBOL -> {
                    chunks.add(buildChunk(cur.text, useComposing = false, random = random))
                    i++
                }
            }
        }
        return chunks
    }

    private fun buildChunk(text: String, useComposing: Boolean, random: Random): InputChunk {
        return InputChunk(
            text = text,
            useComposing = useComposing,
            composingDelayMs = random.nextLong(MIN_COMPOSING_DELAY_MS, MAX_COMPOSING_DELAY_MS + 1L),
            interChunkDelayMs = random.nextLong(MIN_INTER_CHUNK_DELAY_MS, MAX_INTER_CHUNK_DELAY_MS + 1L)
        )
    }

    /**
     * Walks [text] strictly on Unicode code-point boundaries, grouping CRLF (`\r\n`) and
     * Emoji combining sequences (variation selector `U+FE0F`, skin-tone modifiers `U+1F3FB..1F3FF`,
     * combining enclosing keycap `U+20E3`, ZWJ `U+200D` joins) into indivisible grapheme units.
     */
    private fun tokenizeGraphemeUnits(text: String): List<GraphemeUnit> {
        val result = ArrayList<GraphemeUnit>(text.length)
        val len = text.length
        var idx = 0
        while (idx < len) {
            if (text[idx] == '\r' && idx + 1 < len && text[idx + 1] == '\n') {
                result.add(GraphemeUnit("\r\n", GraphemeKind.WHITESPACE_OR_NEWLINE))
                idx += 2
                continue
            }

            val cp = Character.codePointAt(text, idx)
            var nextIdx = text.offsetByCodePoints(idx, 1)

            // Keep regional indicator flag pairs (e.g. 🇨🇳 = two U+1F1E6..U+1F1FF code points) together
            if (isRegionalIndicator(cp) && nextIdx < len) {
                val secondCp = Character.codePointAt(text, nextIdx)
                if (isRegionalIndicator(secondCp)) {
                    nextIdx = text.offsetByCodePoints(nextIdx, 1)
                }
            }

            // Attach trailing emoji variation selectors, skin-tone modifiers, keycap combiners, and ZWJ chains
            var extendedEmoji = Character.isSupplementaryCodePoint(cp) || isEmojiBase(cp)
            while (nextIdx < len) {
                val peek = Character.codePointAt(text, nextIdx)
                when {
                    peek == 0xFE0F || peek == 0xFE0E || peek == 0x20E3 || isSkinToneModifier(peek) -> {
                        nextIdx = text.offsetByCodePoints(nextIdx, 1)
                        extendedEmoji = true
                    }
                    peek == 0x200D -> {
                        // Zero-width joiner: include ZWJ + joined code point if present
                        nextIdx = text.offsetByCodePoints(nextIdx, 1)
                        if (nextIdx < len) {
                            nextIdx = text.offsetByCodePoints(nextIdx, 1)
                        }
                        extendedEmoji = true
                    }
                    else -> break
                }
            }

            val slice = text.substring(idx, nextIdx)
            val kind = when {
                extendedEmoji -> GraphemeKind.EMOJI_OR_SUPPLEMENTARY
                isCjkIdeograph(cp) -> GraphemeKind.CJK
                isAsciiWordChar(cp) -> GraphemeKind.LATIN_OR_DIGIT
                Character.isWhitespace(cp) -> GraphemeKind.WHITESPACE_OR_NEWLINE
                else -> GraphemeKind.PUNCTUATION_OR_SYMBOL
            }
            result.add(GraphemeUnit(slice, kind))
            idx = nextIdx
        }
        return result
    }

    private fun isCjkIdeograph(cp: Int): Boolean {
        return (cp in 0x4E00..0x9FFF) ||
            (cp in 0x3400..0x4DBF) ||
            (cp in 0xF900..0xFAFF) ||
            (cp in 0x3040..0x30FF) || // Hiragana & Katakana
            (cp in 0xAC00..0xD7AF)    // Hangul syllables
    }

    private fun isAsciiWordChar(cp: Int): Boolean {
        return (cp in 'a'.code..'z'.code) ||
            (cp in 'A'.code..'Z'.code) ||
            (cp in '0'.code..'9'.code) ||
            cp == '_'.code
    }

    private fun isRegionalIndicator(cp: Int): Boolean = cp in 0x1F1E6..0x1F1FF

    private fun isSkinToneModifier(cp: Int): Boolean = cp in 0x1F3FB..0x1F3FF

    private fun isEmojiBase(cp: Int): Boolean {
        return (cp in 0x2600..0x27BF) ||
            (cp in 0x2300..0x23FF) ||
            cp == 0x2B50 || cp == 0x2B55 || cp == 0x3030 || cp == 0x303D || cp == 0x3297 || cp == 0x3299
    }
}
