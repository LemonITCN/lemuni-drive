using System.Text;

namespace LemuniDrive;

/// <summary>
/// 二维码编码（docs/desktop.md §6.2：扫码登录的二维码由界面自己生成，Windows 用内置 QR 编码）。
/// 只用字节模式（UTF-8），纠错等级默认 M，自动选最小版本（1～40），按罚分选掩码。
/// 算法照 ISO/IEC 18004，结构参考 Project Nayuki 的 QR Code generator（MIT）。
/// </summary>
internal sealed class QrCode
{
    public enum Ecc { L = 0, M = 1, Q = 2, H = 3 }

    public readonly int Version;
    public readonly int Size;
    public readonly int Mask;
    private readonly bool[,] modules; // [y, x]
    private readonly bool[,] isFunction;

    /// <summary>深色模块（x 列、y 行）</summary>
    public bool this[int x, int y] => x >= 0 && y >= 0 && x < Size && y < Size && modules[y, x];

    private static readonly int[][] EccCodewordsPerBlock =
    {
        new[] { -1, 7, 10, 15, 20, 26, 18, 20, 24, 30, 18, 20, 24, 26, 30, 22, 24, 28, 30, 28, 28, 28, 28, 30, 30, 26, 28, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30 },
        new[] { -1, 10, 16, 26, 18, 24, 16, 18, 22, 22, 26, 30, 22, 22, 24, 24, 28, 28, 26, 26, 26, 26, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28 },
        new[] { -1, 13, 22, 18, 26, 18, 24, 18, 22, 20, 24, 28, 26, 24, 20, 30, 24, 28, 28, 26, 30, 28, 30, 30, 30, 30, 28, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30 },
        new[] { -1, 17, 28, 22, 16, 22, 28, 26, 26, 24, 28, 24, 28, 22, 24, 24, 30, 28, 28, 26, 28, 30, 24, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30 },
    };

    private static readonly int[][] NumErrorCorrectionBlocks =
    {
        new[] { -1, 1, 1, 1, 1, 1, 2, 2, 2, 2, 4, 4, 4, 4, 4, 6, 6, 6, 6, 7, 8, 8, 9, 9, 10, 12, 12, 12, 13, 14, 15, 16, 17, 18, 19, 19, 20, 21, 22, 24, 25 },
        new[] { -1, 1, 1, 1, 2, 2, 4, 4, 4, 5, 5, 5, 8, 9, 9, 10, 10, 11, 13, 14, 16, 17, 17, 18, 20, 21, 23, 25, 26, 28, 29, 31, 33, 35, 37, 38, 40, 43, 45, 47, 49 },
        new[] { -1, 1, 1, 2, 2, 4, 4, 6, 6, 8, 8, 8, 10, 12, 16, 12, 17, 16, 18, 21, 20, 23, 23, 25, 27, 29, 34, 34, 35, 38, 40, 43, 45, 48, 51, 53, 56, 59, 62, 65, 68 },
        new[] { -1, 1, 1, 2, 4, 4, 4, 5, 6, 8, 8, 11, 11, 16, 16, 18, 16, 19, 21, 25, 25, 25, 34, 30, 32, 35, 37, 40, 42, 45, 48, 51, 54, 57, 60, 63, 66, 70, 74, 77, 81 },
    };

    /// <summary>格式信息里的纠错等级编码（L=01、M=00、Q=11、H=10）</summary>
    private static int FormatBits(Ecc e) => e switch { Ecc.L => 1, Ecc.M => 0, Ecc.Q => 3, _ => 2 };

    public static QrCode EncodeText(string text, Ecc ecl = Ecc.M) => EncodeBytes(Encoding.UTF8.GetBytes(text), ecl);

    public static QrCode EncodeBytes(byte[] data, Ecc ecl = Ecc.M)
    {
        int version;
        int used = 0;
        for (version = 1; ; version++)
        {
            var cap = NumDataCodewords(version, ecl) * 8;
            var countBits = version <= 9 ? 8 : 16;
            used = 4 + countBits + data.Length * 8;
            if (used <= cap && data.Length < (1 << countBits)) break;
            if (version >= 40) throw new ArgumentException("内容太长，无法编码成二维码");
        }
        // 版本不变时尽量提高纠错等级
        foreach (var e in new[] { Ecc.Q, Ecc.H })
            if (e > ecl && used <= NumDataCodewords(version, e) * 8) ecl = e;

        var bits = new List<bool>();
        void Append(int val, int len)
        {
            for (var i = len - 1; i >= 0; i--) bits.Add(((val >> i) & 1) != 0);
        }
        Append(4, 4); // 字节模式 0100
        Append(data.Length, version <= 9 ? 8 : 16);
        foreach (var b in data) Append(b, 8);
        var capacity = NumDataCodewords(version, ecl) * 8;
        Append(0, Math.Min(4, capacity - bits.Count));
        Append(0, (8 - bits.Count % 8) % 8);
        for (var pad = 0xEC; bits.Count < capacity; pad ^= 0xEC ^ 0x11) Append(pad, 8);
        var codewords = new byte[bits.Count / 8];
        for (var i = 0; i < bits.Count; i++)
            if (bits[i]) codewords[i >> 3] |= (byte)(1 << (7 - (i & 7)));
        return new QrCode(version, ecl, codewords);
    }

    private QrCode(int ver, Ecc ecl, byte[] dataCodewords)
    {
        Version = ver;
        Size = ver * 4 + 17;
        modules = new bool[Size, Size];
        isFunction = new bool[Size, Size];
        DrawFunctionPatterns(ecl);
        var all = AddEccAndInterleave(dataCodewords, ecl);
        DrawCodewords(all);
        var best = 0;
        var minPenalty = int.MaxValue;
        for (var m = 0; m < 8; m++)
        {
            ApplyMask(m);
            DrawFormatBits(ecl, m);
            var p = Penalty();
            if (p < minPenalty)
            {
                best = m;
                minPenalty = p;
            }
            ApplyMask(m); // 异或两次即撤销
        }
        Mask = best;
        ApplyMask(best);
        DrawFormatBits(ecl, best);
    }

    // ---------- 功能图形 ----------

    private void SetFunction(int x, int y, bool dark)
    {
        modules[y, x] = dark;
        isFunction[y, x] = true;
    }

    private void DrawFunctionPatterns(Ecc ecl)
    {
        for (var i = 0; i < Size; i++)
        {
            SetFunction(6, i, i % 2 == 0);
            SetFunction(i, 6, i % 2 == 0);
        }
        DrawFinder(3, 3);
        DrawFinder(Size - 4, 3);
        DrawFinder(3, Size - 4);
        var pos = AlignmentPositions();
        var n = pos.Length;
        for (var i = 0; i < n; i++)
            for (var j = 0; j < n; j++)
            {
                if (i == 0 && j == 0 || i == 0 && j == n - 1 || i == n - 1 && j == 0) continue;
                DrawAlignment(pos[i], pos[j]);
            }
        DrawFormatBits(ecl, 0);
        DrawVersion();
    }

    private void DrawFinder(int x, int y)
    {
        for (var dy = -4; dy <= 4; dy++)
            for (var dx = -4; dx <= 4; dx++)
            {
                var dist = Math.Max(Math.Abs(dx), Math.Abs(dy));
                int xx = x + dx, yy = y + dy;
                if (xx >= 0 && xx < Size && yy >= 0 && yy < Size) SetFunction(xx, yy, dist != 2 && dist != 4);
            }
    }

    private void DrawAlignment(int x, int y)
    {
        for (var dy = -2; dy <= 2; dy++)
            for (var dx = -2; dx <= 2; dx++)
                SetFunction(x + dx, y + dy, Math.Max(Math.Abs(dx), Math.Abs(dy)) != 1);
    }

    private int[] AlignmentPositions()
    {
        if (Version == 1) return Array.Empty<int>();
        var numAlign = Version / 7 + 2;
        var step = Version == 32 ? 26 : (Version * 4 + numAlign * 2 + 1) / (numAlign * 2 - 2) * 2;
        var result = new int[numAlign];
        result[0] = 6;
        for (int i = numAlign - 1, p = Size - 7; i >= 1; i--, p -= step) result[i] = p;
        return result;
    }

    private void DrawFormatBits(Ecc ecl, int mask)
    {
        var data = FormatBits(ecl) << 3 | mask;
        var rem = data;
        for (var i = 0; i < 10; i++) rem = (rem << 1) ^ ((rem >> 9) * 0x537);
        var bits = (data << 10 | rem) ^ 0x5412;
        bool Bit(int i) => ((bits >> i) & 1) != 0;
        for (var i = 0; i <= 5; i++) SetFunction(8, i, Bit(i));
        SetFunction(8, 7, Bit(6));
        SetFunction(8, 8, Bit(7));
        SetFunction(7, 8, Bit(8));
        for (var i = 9; i < 15; i++) SetFunction(14 - i, 8, Bit(i));
        for (var i = 0; i < 8; i++) SetFunction(Size - 1 - i, 8, Bit(i));
        for (var i = 8; i < 15; i++) SetFunction(8, Size - 15 + i, Bit(i));
        SetFunction(8, Size - 8, true);
    }

    private void DrawVersion()
    {
        if (Version < 7) return;
        var rem = Version;
        for (var i = 0; i < 12; i++) rem = (rem << 1) ^ ((rem >> 11) * 0x1F25);
        var bits = Version << 12 | rem;
        for (var i = 0; i < 18; i++)
        {
            var bit = ((bits >> i) & 1) != 0;
            int a = Size - 11 + i % 3, b = i / 3;
            SetFunction(a, b, bit);
            SetFunction(b, a, bit);
        }
    }

    // ---------- 数据与纠错 ----------

    private static int NumRawDataModules(int ver)
    {
        var result = (16 * ver + 128) * ver + 64;
        if (ver >= 2)
        {
            var numAlign = ver / 7 + 2;
            result -= (25 * numAlign - 10) * numAlign - 55;
            if (ver >= 7) result -= 36;
        }
        return result;
    }

    private static int NumDataCodewords(int ver, Ecc ecl) =>
        NumRawDataModules(ver) / 8 - EccCodewordsPerBlock[(int)ecl][ver] * NumErrorCorrectionBlocks[(int)ecl][ver];

    private byte[] AddEccAndInterleave(byte[] data, Ecc ecl)
    {
        var numBlocks = NumErrorCorrectionBlocks[(int)ecl][Version];
        var blockEccLen = EccCodewordsPerBlock[(int)ecl][Version];
        var rawCodewords = NumRawDataModules(Version) / 8;
        var numShortBlocks = numBlocks - rawCodewords % numBlocks;
        var shortBlockLen = rawCodewords / numBlocks;
        var divisor = RsDivisor(blockEccLen);
        var blocks = new List<byte[]>();
        var k = 0;
        for (var i = 0; i < numBlocks; i++)
        {
            var datLen = shortBlockLen - blockEccLen + (i < numShortBlocks ? 0 : 1);
            var dat = new byte[datLen];
            Array.Copy(data, k, dat, 0, datLen);
            k += datLen;
            var ecc = RsRemainder(dat, divisor);
            var block = new byte[shortBlockLen + 1];
            // 短块在数据末尾多一个占位字节（交织时跳过）
            Array.Copy(dat, 0, block, 0, datLen);
            Array.Copy(ecc, 0, block, shortBlockLen + 1 - blockEccLen, blockEccLen);
            blocks.Add(block);
        }
        var result = new List<byte>(rawCodewords);
        for (var i = 0; i < shortBlockLen + 1; i++)
            for (var j = 0; j < blocks.Count; j++)
                if (i != shortBlockLen - blockEccLen || j >= numShortBlocks) result.Add(blocks[j][i]);
        return result.ToArray();
    }

    private static byte[] RsDivisor(int degree)
    {
        var result = new byte[degree];
        result[degree - 1] = 1;
        var root = 1;
        for (var i = 0; i < degree; i++)
        {
            for (var j = 0; j < result.Length; j++)
            {
                result[j] = (byte)GfMul(result[j], root);
                if (j + 1 < result.Length) result[j] ^= result[j + 1];
            }
            root = GfMul(root, 0x02);
        }
        return result;
    }

    private static byte[] RsRemainder(byte[] data, byte[] divisor)
    {
        var result = new byte[divisor.Length];
        foreach (var b in data)
        {
            var factor = b ^ result[0];
            Array.Copy(result, 1, result, 0, result.Length - 1);
            result[result.Length - 1] = 0;
            for (var i = 0; i < result.Length; i++) result[i] ^= (byte)GfMul(divisor[i], factor);
        }
        return result;
    }

    private static int GfMul(int x, int y)
    {
        var z = 0;
        for (var i = 7; i >= 0; i--)
        {
            z = (z << 1) ^ ((z >> 7) * 0x11D);
            z ^= ((y >> i) & 1) * x;
        }
        return z & 0xff;
    }

    private void DrawCodewords(byte[] data)
    {
        var i = 0;
        for (var right = Size - 1; right >= 1; right -= 2)
        {
            if (right == 6) right = 5;
            for (var vert = 0; vert < Size; vert++)
                for (var j = 0; j < 2; j++)
                {
                    var x = right - j;
                    var upward = ((right + 1) & 2) == 0;
                    var y = upward ? Size - 1 - vert : vert;
                    if (!isFunction[y, x] && i < data.Length * 8)
                    {
                        modules[y, x] = ((data[i >> 3] >> (7 - (i & 7))) & 1) != 0;
                        i++;
                    }
                }
        }
    }

    private void ApplyMask(int mask)
    {
        for (var y = 0; y < Size; y++)
            for (var x = 0; x < Size; x++)
            {
                if (isFunction[y, x]) continue;
                var invert = mask switch
                {
                    0 => (x + y) % 2 == 0,
                    1 => y % 2 == 0,
                    2 => x % 3 == 0,
                    3 => (x + y) % 3 == 0,
                    4 => (x / 3 + y / 2) % 2 == 0,
                    5 => x * y % 2 + x * y % 3 == 0,
                    6 => (x * y % 2 + x * y % 3) % 2 == 0,
                    _ => ((x + y) % 2 + x * y % 3) % 2 == 0,
                };
                if (invert) modules[y, x] = !modules[y, x];
            }
    }

    /// <summary>掩码罚分（规则 1～4）</summary>
    private int Penalty()
    {
        var result = 0;
        // 规则 1：同色连续 5 个及以上；规则 3：类似定位图形的 1011101 前后带 4 个浅色
        for (var pass = 0; pass < 2; pass++)
            for (var a = 0; a < Size; a++)
            {
                var run = 0;
                var prev = false;
                for (var b = 0; b < Size; b++)
                {
                    var c = pass == 0 ? modules[a, b] : modules[b, a];
                    if (b > 0 && c == prev) run++;
                    else
                    {
                        if (run >= 5) result += run - 2;
                        run = 1;
                        prev = c;
                    }
                }
                if (run >= 5) result += run - 2;
                for (var b = 0; b + 6 < Size; b++)
                {
                    bool M(int i) => pass == 0 ? modules[a, i] : modules[i, a];
                    if (!(M(b) && !M(b + 1) && M(b + 2) && M(b + 3) && M(b + 4) && !M(b + 5) && M(b + 6))) continue;
                    bool LightRun(int from, int to)
                    {
                        for (var i = from; i < to; i++)
                            if (i >= 0 && i < Size && M(i)) return false;
                        return true;
                    }
                    if (LightRun(b - 4, b) || LightRun(b + 7, b + 11)) result += 40;
                }
            }
        // 规则 2：2×2 同色块
        for (var y = 0; y < Size - 1; y++)
            for (var x = 0; x < Size - 1; x++)
            {
                var c = modules[y, x];
                if (c == modules[y, x + 1] && c == modules[y + 1, x] && c == modules[y + 1, x + 1]) result += 3;
            }
        // 规则 4：深浅比例
        var dark = 0;
        for (var y = 0; y < Size; y++)
            for (var x = 0; x < Size; x++)
                if (modules[y, x]) dark++;
        var total = Size * Size;
        var k = (Math.Abs(dark * 20 - total * 10) + total - 1) / total - 1;
        result += Math.Max(0, k) * 10;
        return result;
    }
}
