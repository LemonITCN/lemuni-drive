package cn.lemonit.lemunidrive.core

import cn.lemonit.lemunidrive.mobile.Mobile

/** 经 gomobile 绑定层调用进程内的 Go 内核。 */
object GoCore : CoreBridge {
    fun start(dataDir: String, optionsJson: String) = Mobile.start(dataDir, optionsJson)
    fun stop() = Mobile.stop()
    fun isRunning(): Boolean = Mobile.isRunning()
    fun version(): String = Mobile.version()

    override fun call(method: String, path: String, headers: Map<String, String>, body: ByteArray?): RawResponse {
        val r = Mobile.call(method, path, HeaderCodec.encode(headers), body ?: ByteArray(0))
        return RawResponse(r.status.toInt(), HeaderCodec.decode(r.headersJSON), r.body ?: ByteArray(0))
    }

    override fun openStream(method: String, path: String, headers: Map<String, String>): CoreStream {
        val s = Mobile.openStream(method, path, HeaderCodec.encode(headers))
        val hs = HeaderCodec.decode(s.headersJSON)
        return object : CoreStream {
            override val status = s.status.toInt()
            override val headers = hs
            override fun read(max: Int): ByteArray = s.read(max.toLong()) ?: ByteArray(0)
            override fun close() {
                runCatching { s.close() }
            }
        }
    }

    override fun openUpload(method: String, path: String, headers: Map<String, String>, contentLength: Long): CoreUpload {
        val u = Mobile.openUpload(method, path, HeaderCodec.encode(headers), contentLength)
        return object : CoreUpload {
            override fun write(chunk: ByteArray) = u.write(chunk)
            override fun finish(): RawResponse {
                val r = u.finish()
                return RawResponse(r.status.toInt(), HeaderCodec.decode(r.headersJSON), r.body ?: ByteArray(0))
            }
            override fun abort() = u.abort()
        }
    }

    override fun subscribeEvents(query: String): CoreEvents {
        val e = Mobile.subscribeEvents(query)
        return object : CoreEvents {
            override fun next(): String = e.next().orEmpty()
            override fun close() {
                runCatching { e.close() }
            }
        }
    }
}
