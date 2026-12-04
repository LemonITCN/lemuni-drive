package cn.lemonit.lemunidrive.logic

/**
 * 设计令牌（docs/design.md §1）的颜色值，ARGB；界面层转成 Compose 的 Color。
 * 放在纯逻辑里是为了在 JVM 上校验对比度（强调色三件套在深浅色下都要可读）。
 */
data class Tokens(
    val bg: Long,
    val win: Long,
    val side: Long,
    val surface: Long,
    val surface2: Long,
    val line: Long,
    val fg: Long,
    val fg2: Long,
    val fg3: Long,
    val accent: Long,
    val accentSoft: Long,
    val accentInk: Long,
    val warn: Long,
    val warnSoft: Long,
    val danger: Long,
)

/** 一种强调色在浅色或深色下的三件套：accent、accent-soft（选中底色）、accent-ink（选中文字）。 */
data class AccentSet(val accent: Long, val soft: Long, val ink: Long)

object Palette {
    val light = Tokens(
        bg = 0xFFEEF1EE, win = 0xFFF8FAF8, side = 0xFFF1F4F1, surface = 0xFFFFFFFF, surface2 = 0xFFF4F7F4, line = 0xFFE1E7E1,
        fg = 0xFF17201A, fg2 = 0xFF5C685F, fg3 = 0xFF8B968E,
        accent = 0xFF2F9E57, accentSoft = 0xFFE3F3E8, accentInk = 0xFF1F7A40,
        warn = 0xFFC27A12, warnSoft = 0xFFFBF0DD, danger = 0xFFC8463C,
    )

    val dark = Tokens(
        bg = 0xFF0F1311, win = 0xFF161B18, side = 0xFF131815, surface = 0xFF1C221E, surface2 = 0xFF212823, line = 0xFF2A322D,
        fg = 0xFFE8EEE9, fg2 = 0xFFA3ADA6, fg3 = 0xFF6F7A72,
        accent = 0xFF4CC277, accentSoft = 0xFF1D3325, accentInk = 0xFF7FDCA0,
        warn = 0xFFE0A54A, warnSoft = 0xFF3A2E18, danger = 0xFFE36B60,
    )

    /** 预设强调色。跟随系统时由界面层用系统取色经 [accentFrom] 生成，取不到时用柠檬绿。 */
    fun accent(c: AccentChoice, dark: Boolean): AccentSet = when (c) {
        AccentChoice.LEMON, AccentChoice.SYSTEM ->
            if (dark) AccentSet(0xFF4CC277, 0xFF1D3325, 0xFF7FDCA0) else AccentSet(0xFF2F9E57, 0xFFE3F3E8, 0xFF1F7A40)
        AccentChoice.OCEAN -> if (dark) AccentSet(0xFF5AA9E6, 0xFF17293A, 0xFF8CC6F2) else AccentSet(0xFF1F78C1, 0xFFE2EEF8, 0xFF155E96)
        AccentChoice.INDIGO -> if (dark) AccentSet(0xFF8E8CF0, 0xFF25244A, 0xFFB7B6FA) else AccentSet(0xFF5856D6, 0xFFECEBFB, 0xFF403EB0)
        AccentChoice.CORAL -> if (dark) AccentSet(0xFFF08A5D, 0xFF3A2419, 0xFFF7B293) else AccentSet(0xFFD2602B, 0xFFFBEAE1, 0xFFA3461B)
        AccentChoice.GRAPHITE -> if (dark) AccentSet(0xFFAEB8B2, 0xFF2A302C, 0xFFD6DDD8) else AccentSet(0xFF4A5550, 0xFFE6EAE8, 0xFF2E3632)
    }

    fun tokens(dark: Boolean, accent: AccentSet): Tokens =
        (if (dark) this.dark else light).copy(accent = accent.accent, accentSoft = accent.soft, accentInk = accent.ink)

    /** 由系统取色的主色生成三件套：调到与内容区底色对比够、选中文字在选中底色上可读。 */
    fun accentFrom(seed: Long, dark: Boolean): AccentSet {
        val base = if (dark) this.dark else light
        var a = seed or 0xFF000000
        var guard = 0
        while (contrast(a, base.surface) < 3.0 && guard++ < 20) a = if (dark) mix(a, 0xFFFFFFFF, 0.12) else mix(a, 0xFF000000, 0.12)
        val soft = mix(a, base.surface, if (dark) 0.80 else 0.86)
        var ink = if (dark) mix(a, 0xFFFFFFFF, 0.35) else mix(a, 0xFF000000, 0.25)
        guard = 0
        while (contrast(ink, soft) < 4.5 && guard++ < 20) ink = if (dark) mix(ink, 0xFFFFFFFF, 0.15) else mix(ink, 0xFF000000, 0.15)
        return AccentSet(a, soft, ink)
    }

    /** 两色按 t（0~1，越大越接近 b）线性混合，结果不透明。 */
    fun mix(a: Long, b: Long, t: Double): Long {
        fun ch(c: Long, s: Int) = ((c shr s) and 0xFF).toDouble()
        fun m(s: Int): Long = Math.round(ch(a, s) * (1 - t) + ch(b, s) * t).coerceIn(0L, 255L)
        return (0xFFL shl 24) or (m(16) shl 16) or (m(8) shl 8) or m(0)
    }

    /** WCAG 相对亮度。 */
    fun luminance(c: Long): Double {
        fun lin(v: Long): Double {
            val s = v / 255.0
            return if (s <= 0.03928) s / 12.92 else Math.pow((s + 0.055) / 1.055, 2.4)
        }
        return 0.2126 * lin((c shr 16) and 0xFF) + 0.7152 * lin((c shr 8) and 0xFF) + 0.0722 * lin(c and 0xFF)
    }

    fun contrast(a: Long, b: Long): Double {
        val la = luminance(a)
        val lb = luminance(b)
        return (maxOf(la, lb) + 0.05) / (minOf(la, lb) + 0.05)
    }
}
