#!/usr/bin/env python3
"""文案检查（不需要设备，CI 也能跑）：
1. core/Strings.ets 里中文与英文的键完全一致、没有重复键；
2. 界面里 t('…') 用到的固定键都存在；动态前缀（t('status.' + …) 等）至少有一个键；
3. 两种语言里同一个键的 {0}、{1} 参数个数一致。

用法：python3 scripts/check-i18n.py
"""
import os
import re
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
ETS = os.path.join(ROOT, "entry", "src", "main", "ets")


def table(text, name):
    m = re.search(r"export const %s: Record<string, string> = \{(.*?)\n\};" % name, text, re.S)
    if not m:
        sys.exit("找不到 %s" % name)
    keys = re.findall(r"^\s*'([^']+)':\s*'((?:[^'\\]|\\.)*)',?\s*$", m.group(1), re.M)
    return keys


def main():
    text = open(os.path.join(ETS, "core", "Strings.ets"), encoding="utf-8").read()
    zh = table(text, "ZH")
    en = table(text, "EN")
    errors = []
    for lang, items in (("ZH", zh), ("EN", en)):
        seen = set()
        for k, _ in items:
            if k in seen:
                errors.append("%s 重复的键：%s" % (lang, k))
            seen.add(k)
    zk = dict(zh)
    ek = dict(en)
    for k in sorted(set(zk) - set(ek)):
        errors.append("EN 缺少：%s" % k)
    for k in sorted(set(ek) - set(zk)):
        errors.append("ZH 缺少：%s" % k)
    for k in sorted(set(zk) & set(ek)):
        a = sorted(set(re.findall(r"\{\d\}", zk[k])))
        b = sorted(set(re.findall(r"\{\d\}", ek[k])))
        if a != b:
            errors.append("参数不一致：%s（%s / %s）" % (k, a, b))

    used = set()
    prefixes = set()
    for dp, _, fs in os.walk(ETS):
        for f in fs:
            if not f.endswith(".ets") or f == "Strings.ets":
                continue
            src = open(os.path.join(dp, f), encoding="utf-8").read()
            for m in re.finditer(r"\bt\('([^']+)'\s*([,)+])", src):
                (prefixes if m.group(2) == "+" else used).add(m.group(1))
            for m in re.finditer(r"\bhas\('([^']+)'\s*\+", src):
                prefixes.add(m.group(1))
    for k in sorted(used):
        if k not in zk:
            errors.append("界面用到但没有文案：%s" % k)
    for p in sorted(prefixes):
        if not any(k.startswith(p) for k in zk):
            errors.append("动态前缀没有任何文案：%s" % p)

    if errors:
        print("\n".join(errors))
        sys.exit(1)
    print("文案检查通过：%d 个键，界面固定引用 %d 个，动态前缀 %d 个" % (len(zk), len(used), len(prefixes)))


if __name__ == "__main__":
    main()
