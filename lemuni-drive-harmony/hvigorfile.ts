import { appTasks } from '@ohos/hvigor-ohos-plugin';
import * as fs from 'fs';
import * as path from 'path';

// 本机的调试 / 发布签名（含本机路径与加密口令，不入库）：signing.local.json，
// 或环境变量 LEMUNIDRIVE_OHOS_SIGNING 指向的同格式文件。格式：{ "type": "HarmonyOS", "material": { ... } }，
// material 即 DevEco Studio「Automatically generate signature」写进 build-profile.json5 的那一段。
function localSigning(): object | undefined {
  const file = process.env.LEMUNIDRIVE_OHOS_SIGNING ?? path.join(__dirname, 'signing.local.json');
  if (!fs.existsSync(file)) {
    return undefined;
  }
  const cfg = JSON.parse(fs.readFileSync(file, 'utf-8'));
  return { type: cfg.type ?? 'HarmonyOS', material: cfg.material };
}

const signing = localSigning();

export default {
  system: appTasks,
  plugins: [],
  config: signing ? { ohos: { overrides: { signingConfig: signing } } } : {}
}
