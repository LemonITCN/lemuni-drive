package cn.lemonit.lemunidrive.core

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import java.io.File
import java.security.KeyStore
import java.security.SecureRandom
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/**
 * 内核主密钥（32 字节，加密存储凭据、Cookie、令牌，docs/spec.md §4.1）的保管：
 * 用 Android Keystore 里不可导出的 AES 密钥包装后存在 noBackupFilesDir，启动内核时以 master_key 传入，
 * 数据目录里不出现明文 master.key。设备不支持 Keystore 时退回内核自己生成的 master.key（App 私有目录，0600）。
 */
object KeyVault {
    private const val ALIAS = "lemuni-drive-master-wrap"
    private const val FILE = "master.key.wrapped"

    class Unrecoverable(msg: String, cause: Throwable?) : Exception(msg, cause)

    /** 返回 base64 主密钥；返回 null 表示由内核自己管理 master.key。 */
    fun masterKey(context: Context, dataDir: File): String? {
        val wrapped = File(context.noBackupFilesDir, FILE)
        if (wrapped.isFile) {
            return try {
                Base64.encodeToString(unwrap(wrapped.readBytes()), Base64.NO_WRAP)
            } catch (e: Exception) {
                throw Unrecoverable("无法用系统密钥库解开主密钥", e)
            }
        }
        // 已有内核自己生成的 master.key（旧数据或 Keystore 不可用时建的）：继续用它
        if (File(dataDir, "master.key").isFile) return null
        return try {
            val key = ByteArray(32).also { SecureRandom().nextBytes(it) }
            val tmp = File(context.noBackupFilesDir, "$FILE.tmp")
            tmp.writeBytes(wrap(key))
            check(tmp.renameTo(wrapped))
            Base64.encodeToString(key, Base64.NO_WRAP)
        } catch (_: Exception) {
            null
        }
    }

    private fun secretKey(): SecretKey {
        val ks = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }
        (ks.getKey(ALIAS, null) as? SecretKey)?.let { return it }
        val gen = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore")
        gen.init(
            KeyGenParameterSpec.Builder(ALIAS, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setKeySize(256)
                .build(),
        )
        return gen.generateKey()
    }

    private fun wrap(plain: ByteArray): ByteArray {
        val c = Cipher.getInstance("AES/GCM/NoPadding")
        c.init(Cipher.ENCRYPT_MODE, secretKey())
        val iv = c.iv
        return byteArrayOf(iv.size.toByte()) + iv + c.doFinal(plain)
    }

    private fun unwrap(blob: ByteArray): ByteArray {
        val n = blob[0].toInt()
        val iv = blob.copyOfRange(1, 1 + n)
        val c = Cipher.getInstance("AES/GCM/NoPadding")
        c.init(Cipher.DECRYPT_MODE, secretKey(), GCMParameterSpec(128, iv))
        return c.doFinal(blob, 1 + n, blob.size - 1 - n)
    }
}
