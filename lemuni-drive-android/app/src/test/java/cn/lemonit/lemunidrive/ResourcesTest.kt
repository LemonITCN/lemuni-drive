package cn.lemonit.lemunidrive

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File
import javax.xml.parsers.DocumentBuilderFactory

/**
 * 界面文案：中英文两份的键必须一致、占位符一致，不含 emoji；代码里用到的键都有定义。
 * 单元测试的工作目录是 app 模块目录。
 */
class ResourcesTest {
    private fun strings(dir: String): Map<String, String> {
        val f = File("src/main/res/$dir/strings.xml")
        val doc = DocumentBuilderFactory.newInstance().newDocumentBuilder().parse(f)
        val nodes = doc.getElementsByTagName("string")
        return (0 until nodes.length).associate { i ->
            val n = nodes.item(i)
            n.attributes.getNamedItem("name").nodeValue to n.textContent
        }
    }

    private val placeholder = Regex("%\\d+\\$[sd]")

    @Test
    fun zhAndEnHaveSameKeysAndPlaceholders() {
        val en = strings("values")
        val zh = strings("values-zh")
        assertEquals(en.keys - setOf("app_name"), zh.keys)
        for ((k, v) in zh) {
            assertEquals("占位符不一致：$k", placeholder.findAll(en[k]!!).map { it.value }.toSet(), placeholder.findAll(v).map { it.value }.toSet())
        }
    }

    @Test
    fun noEmoji() {
        val all = strings("values").values + strings("values-zh").values
        for (s in all) {
            assertTrue("文案里不能有 emoji：$s", s.codePoints().noneMatch { it in 0x1F000..0x1FAFF || it in 0x2600..0x27BF })
        }
    }

    @Test
    fun everyUsedKeyIsDefined() {
        val defined = strings("values").keys
        val used = File("src/main/java").walkTopDown().filter { it.extension == "kt" }
            .flatMap { Regex("R\\.string\\.([a-z0-9_]+)").findAll(it.readText()).map { m -> m.groupValues[1] } }.toSet()
        assertTrue("未定义的文案键：${used - defined}", (used - defined).isEmpty())
    }
}
