// 把 dist 复制到内核的嵌入目录 lemuni-drive-core/internal/web/dist（go:embed 打包进 lemuni-drive）。
// 目录约定见 README.md「嵌入内核」。只复制，不改动内核其他文件。
import { cpSync, existsSync, mkdirSync, rmSync, writeFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const here = dirname(fileURLToPath(import.meta.url))
const src = resolve(here, '../dist')
const dst = resolve(here, '../../lemuni-drive-core/internal/web/dist')
if (!existsSync(resolve(src, 'index.html'))) {
  console.error('dist/index.html 不存在，请先运行 npm run build')
  process.exit(1)
}
rmSync(dst, { recursive: true, force: true })
mkdirSync(dst, { recursive: true })
cpSync(src, dst, { recursive: true })
// 占位文件：让空目录也能被 git 跟踪，go:embed 不会因目录为空而编译失败
writeFileSync(resolve(dst, '.gitkeep'), '')
console.log('已复制到', dst)
