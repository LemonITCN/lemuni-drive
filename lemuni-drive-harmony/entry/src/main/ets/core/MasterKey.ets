import { asset } from '@kit.AssetStoreKit';
import { cryptoFramework } from '@kit.CryptoArchitectureKit';
import { util } from '@kit.ArkTS';
import { fileIo } from '@kit.CoreFileKit';
import { BusinessError } from '@kit.BasicServicesKit';
import { prefs } from '../model/Prefs';

/**
 * 内核主密钥（spec §12.3）放进系统的关键资产存储（Asset Store），以 {"master_key": "<base64>"} 交给内核，
 * 这样数据目录里不会有 master.key。关键资产存储用不了时退回内核默认做法（数据目录里的 master.key，仅本应用可读），
 * 并记住这个选择：之后一直用同一种方式，免得密钥对不上、已保存的凭据解不开。
 */

const ALIAS: string = 'cn.lemonit.lemunidrive.master_key';

function aliasBytes(): Uint8Array {
  return new util.TextEncoder().encodeInto(ALIAS);
}

async function queryKey(): Promise<Uint8Array | null> {
  const q: asset.AssetMap = new Map();
  q.set(asset.Tag.ALIAS, aliasBytes());
  q.set(asset.Tag.RETURN_TYPE, asset.ReturnType.ALL);
  try {
    const res: asset.AssetMap[] = await asset.query(q);
    if (res.length === 0) {
      return null;
    }
    const v = res[0].get(asset.Tag.SECRET);
    return v instanceof Uint8Array ? v as Uint8Array : null;
  } catch (e) {
    if ((e as BusinessError).code === asset.ErrorCode.NOT_FOUND) {
      return null;
    }
    throw e as Error;
  }
}

async function addKey(key: Uint8Array): Promise<void> {
  const a: asset.AssetMap = new Map();
  a.set(asset.Tag.ALIAS, aliasBytes());
  a.set(asset.Tag.SECRET, key);
  a.set(asset.Tag.ACCESSIBILITY, asset.Accessibility.DEVICE_FIRST_UNLOCKED);
  await asset.add(a);
}

/** 返回交给内核的 master_key（base64）；返回空串表示用数据目录里的 master.key。 */
export async function masterKey(dataDir: string): Promise<string> {
  const b64 = new util.Base64Helper();
  if (prefs.masterKeyMode === 'file') {
    return '';
  }
  if (prefs.masterKeyMode.length === 0 && fileIo.accessSync(dataDir + '/master.key')) {
    // 数据目录里已经有内核生成的主密钥：继续用它
    prefs.setMasterKeyMode('file');
    return '';
  }
  if (prefs.masterKeyMode === 'asset') {
    // 已经用关键资产存储保存过：读不到就报错，不能悄悄换一把新密钥
    const k = await queryKey();
    if (k === null || k.length !== 32) {
      throw new Error('master key missing from Asset Store');
    }
    return b64.encodeToStringSync(k);
  }
  // 第一次启动：生成并保存
  try {
    let k = await queryKey();
    if (k === null || k.length !== 32) {
      k = cryptoFramework.createRandom().generateRandomSync(32).data;
      await addKey(k);
    }
    prefs.setMasterKeyMode('asset');
    return b64.encodeToStringSync(k);
  } catch (e) {
    prefs.setMasterKeyMode('file');
    return '';
  }
}
