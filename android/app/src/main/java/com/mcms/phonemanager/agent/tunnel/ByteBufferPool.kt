package com.mcms.phonemanager.agent.tunnel

import java.nio.ByteBuffer
import java.util.ArrayDeque
import java.util.concurrent.atomic.AtomicInteger

/**
 * Fixed bounded ByteBuffer pool for the single-thread NIO Selector engine.
 *
 * Caps pooled memory strictly at [maxBuffers] * [bufferSize] (default: 64 * 16 KB = 1 MB)
 * to eliminate GC churn during high-throughput 4G SOCKS5 / ADB relays while guaranteeing
 * bounded resident memory (PSS).
 */
class ByteBufferPool(
    val bufferSize: Int = DEFAULT_BUFFER_SIZE,
    val maxBuffers: Int = DEFAULT_MAX_BUFFERS
) {
    companion object {
        const val DEFAULT_BUFFER_SIZE = 16 * 1024 // Matches Smux MAX_FRAME_SIZE
        const val DEFAULT_MAX_BUFFERS = 64        // 64 * 16 KB = 1 MB hard cap
    }

    private val lock = Any()
    private val pool = ArrayDeque<ByteBuffer>(maxBuffers)
    private val allocatedCount = AtomicInteger(0)
    private val inUseCount = AtomicInteger(0)

    /**
     * Acquire a cleared [ByteBuffer] of capacity [bufferSize].
     * If pool is empty and under [maxBuffers], allocates a new pooled buffer;
     * otherwise allocates a temporary unpooled buffer (not retained on release) so
     * callers never deadlock under extreme burst load.
     */
    fun acquire(): ByteBuffer {
        val buf = synchronized(lock) {
            if (pool.isNotEmpty()) pool.removeFirst() else null
        }
        inUseCount.incrementAndGet()
        if (buf != null) {
            buf.clear()
            return buf
        }
        allocatedCount.incrementAndGet()
        return ByteBuffer.allocate(bufferSize)
    }

    /** Return a buffer to the pool if its capacity matches and pool is below [maxBuffers]. */
    fun release(buffer: ByteBuffer?) {
        if (buffer == null) return
        inUseCount.decrementAndGet()
        if (buffer.capacity() != bufferSize || buffer.isDirect) return
        buffer.clear()
        synchronized(lock) {
            if (pool.size < maxBuffers) {
                pool.addFirst(buffer)
            }
        }
    }

    fun clear() {
        synchronized(lock) {
            pool.clear()
        }
    }

    fun pooledCount(): Int = synchronized(lock) { pool.size }
    fun activeInUse(): Int = inUseCount.get().coerceAtLeast(0)
    fun totalAllocated(): Int = allocatedCount.get()
}
