package dev.mygo

import android.media.AudioAttributes
import android.media.AudioFormat
import android.media.AudioTrack
import java.nio.ByteBuffer
import java.nio.ByteOrder

/**
 * The sound of package audio, through AudioTrack: Go's output writes from a
 * thread of its own, which AudioTrack makes wait while it holds enough.
 */
object Sound {
    private var track: AudioTrack? = null

    fun open(c: AudioOpenCall): AudioOpenReply {
        val r = AudioOpenReply()
        try {
            val format = AudioFormat.Builder().setSampleRate(c.rate.toInt()).setChannelMask(AudioFormat.CHANNEL_OUT_STEREO)
                .setEncoding(AudioFormat.ENCODING_PCM_FLOAT).build()
            val least = AudioTrack.getMinBufferSize(c.rate.toInt(), AudioFormat.CHANNEL_OUT_STEREO, AudioFormat.ENCODING_PCM_FLOAT)
            val asked = (c.rate * c.ahead / 1000 * 8).toInt()
            val t = AudioTrack.Builder()
                .setAudioAttributes(AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_MEDIA).setContentType(AudioAttributes.CONTENT_TYPE_MUSIC).build())
                .setAudioFormat(format).setBufferSizeInBytes(maxOf(least, asked)).setTransferMode(AudioTrack.MODE_STREAM)
                .setPerformanceMode(AudioTrack.PERFORMANCE_MODE_LOW_LATENCY).build()
            t.play()
            track = t
        } catch (e: Exception) {
            r.error = "audio: $e"
        }
        return r
    }

    fun write(c: AudioWriteCall): AudioWriteReply {
        val r = AudioWriteReply()
        val t = track
        if (t == null) {
            r.error = "audio: closed"
            return r
        }
        val b = ByteBuffer.wrap(c.samples).order(ByteOrder.LITTLE_ENDIAN).asFloatBuffer()
        val a = FloatArray(b.remaining())
        b.get(a)
        writeAll(a.size) { offset, count -> t.write(a, offset, count, AudioTrack.WRITE_BLOCKING) }?.let { n ->
            r.error = "audio: AudioTrack error $n"
        }
        return r
    }

    /**
     * Writes all [size] floats, retrying short writes and returning the
     * non-positive result if AudioTrack stops accepting samples or fails.
     */
    internal fun writeAll(size: Int, write: (offset: Int, count: Int) -> Int): Int? {
        var offset = 0
        while (offset < size) {
            val n = write(offset, size - offset)
            if (n <= 0) return n
            offset += n
        }
        return null
    }

    fun close() {
        track?.run {
            stop()
            release()
        }
        track = null
    }
}
