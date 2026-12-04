package cn.lemonit.lemunidrive.logic

/**
 * 应用内剪贴板（docs/design.md §7「手机：应用内复制 / 粘贴」）：复制或剪切若干统一路径，到别的目录「粘贴到这里」。
 * 剪切粘贴一次后清空，复制可以反复粘贴。
 */
data class AppClip(val paths: List<String>, val cut: Boolean) {
    val count get() = paths.size
}

/** 粘贴时的同名冲突处理（接口的 conflict）。 */
enum class ConflictPolicy(val api: String) { REPLACE("overwrite"), KEEP_BOTH("rename"), SKIP("skip") }

object Paste {
    /** 不能粘贴的原因。 */
    enum class Problem { INTO_ITSELF, SAME_PLACE_CUT, NO_STORAGE }

    /** 一项粘贴：src → dst（dst 是目标目录里的完整路径）。 */
    data class Op(val src: String, val dst: String)

    /**
     * 生成粘贴计划：目录不能粘贴进自身或子目录；剪切到原目录什么都不做；目标必须在某个存储里。
     * 返回 (计划, 被跳过的问题)。
     */
    fun plan(clip: AppClip, dstDir: String): Pair<List<Op>, List<Pair<String, Problem>>> {
        val dir = Paths.normalize(dstDir)
        val ops = mutableListOf<Op>()
        val problems = mutableListOf<Pair<String, Problem>>()
        for (raw in clip.paths) {
            val src = Paths.normalize(raw)
            when {
                Storages.storageOf(dir).isEmpty() -> problems += src to Problem.NO_STORAGE
                dir == src || dir.startsWith("$src/") -> problems += src to Problem.INTO_ITSELF
                clip.cut && Paths.parent(src) == dir -> problems += src to Problem.SAME_PLACE_CUT
                else -> ops += Op(src, Paths.join(dir, Paths.name(src)))
            }
        }
        return ops to problems
    }

    /** 与目标目录现有名字重名的项（复制到原目录也算重名，这时「保留两者」会自动改名）。 */
    fun conflicts(ops: List<Op>, existingNames: Set<String>): List<Op> = ops.filter { Paths.name(it.dst) in existingNames }
}
