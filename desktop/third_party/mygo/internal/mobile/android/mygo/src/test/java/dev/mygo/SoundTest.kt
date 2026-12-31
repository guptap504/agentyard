package dev.mygo

import android.media.AudioTrack
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class SoundTest {
    @Test fun writeAllCompletesFullWrite() {
        val calls = mutableListOf<Pair<Int, Int>>()
        val err = Sound.writeAll(256) { offset, count ->
            calls += offset to count
            count
        }
        assertNull(err)
        assertEquals(listOf(0 to 256), calls)
    }

    @Test fun writeAllLoopsOverShortWrites() {
        val chunks = ArrayDeque(listOf(64, 100, 92))
        val calls = mutableListOf<Pair<Int, Int>>()
        val err = Sound.writeAll(256) { offset, count ->
            calls += offset to count
            chunks.removeFirst()
        }
        assertNull(err)
        assertEquals(listOf(0 to 256, 64 to 192, 164 to 92), calls)
    }

    @Test fun writeAllFailsOnZeroReturn() {
        val chunks = ArrayDeque(listOf(64, 0))
        val calls = mutableListOf<Pair<Int, Int>>()
        val err = Sound.writeAll(256) { offset, count ->
            calls += offset to count
            chunks.removeFirst()
        }
        assertEquals(0, err)
        assertEquals(listOf(0 to 256, 64 to 192), calls)
    }

    @Test fun writeAllFailsOnNegativeError() {
        val err = Sound.writeAll(256) { _, _ -> AudioTrack.ERROR_DEAD_OBJECT }
        assertEquals(AudioTrack.ERROR_DEAD_OBJECT, err)
    }

    @Test fun writeAllEmptyIsNoOp() {
        var called = false
        val err = Sound.writeAll(0) { _, _ ->
            called = true
            0
        }
        assertNull(err)
        assertEquals(false, called)
    }
}
