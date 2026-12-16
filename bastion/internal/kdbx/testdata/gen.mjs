// 試験用の保管庫（kdbx）を、nagi-vault の画面と同じ kdbxweb で作る。
// リポジトリのルートで実行する: node bastion/internal/kdbx/testdata/gen.mjs
// 作ったファイルはコミットする（Go のテストは Node を使わない）。
import { writeFileSync } from 'node:fs';
import * as kdbxNs from 'kdbxweb';
import { argon2d, argon2id } from 'hash-wasm';

const kdbxweb = kdbxNs.default ?? kdbxNs;
const dir = new URL('./', import.meta.url);

kdbxweb.CryptoEngine.setArgon2Impl(async (password, salt, memory, iterations, length, parallelism, type) => {
  const fn = type === kdbxweb.CryptoEngine.Argon2TypeArgon2id ? argon2id : argon2d;
  const out = await fn({ password: new Uint8Array(password), salt: new Uint8Array(salt), memorySize: memory, iterations, hashLength: length, parallelism, outputType: 'binary' });
  return out.buffer.slice(out.byteOffset, out.byteOffset + out.byteLength);
});

export const PASSWORD = 'correct horse battery staple';
const pv = (s) => kdbxweb.ProtectedValue.fromString(s);

async function make(name, { kdf, cipher, memoryKiB = 1024, iterations = 1, parallelism = 1, rounds = 1000 }) {
  const db = kdbxweb.Kdbx.create(new kdbxweb.Credentials(pv(PASSWORD)), 'test');
  db.setVersion(4);
  db.setKdf(kdf);
  const p = db.header.kdfParameters;
  if (kdf === kdbxweb.Consts.KdfId.Aes) {
    p.set('R', kdbxweb.VarDictionary.ValueType.UInt64, kdbxweb.Int64.from(rounds));
  } else {
    p.set('M', kdbxweb.VarDictionary.ValueType.UInt64, kdbxweb.Int64.from(memoryKiB * 1024));
    p.set('I', kdbxweb.VarDictionary.ValueType.UInt64, kdbxweb.Int64.from(iterations));
    p.set('P', kdbxweb.VarDictionary.ValueType.UInt32, parallelism);
  }
  db.header.dataCipherUuid = new kdbxweb.KdbxUuid(cipher);

  const root = db.getDefaultGroup();
  // 履歴つきの項目（履歴の中の保護された値で、内側の暗号の鍵の流れの順番を確かめる）
  const gh = db.createEntry(root);
  gh.fields.set('Title', 'GitHub');
  gh.fields.set('UserName', 'ai-bot');
  gh.fields.set('Password', pv('old-1'));
  gh.fields.set('URL', 'https://github.com/login');
  gh.pushHistory();
  gh.fields.set('Password', pv('old-2'));
  gh.pushHistory();
  gh.fields.set('Password', pv('gh-secret'));
  gh.fields.set('Notes', 'メモ\n2 行目');
  gh.fields.set('Token', pv('ghp_token'));
  gh.fields.set('Plain', 'not protected');
  gh.binaries.set('key.txt', await db.createBinary(pv('attachment')));

  const dev = db.createGroup(root, '開発');
  const sub = db.createGroup(dev, 'API');
  const api = db.createEntry(sub);
  api.fields.set('Title', 'Example API');
  api.fields.set('UserName', 'svc');
  api.fields.set('Password', pv('api-secret'));
  api.fields.set('URL', 'api.example.com');

  const empty = db.createEntry(root);
  empty.fields.set('Title', '空のパスワード');
  empty.fields.set('Password', pv(''));

  const old = db.createEntry(root);
  old.fields.set('Title', 'Old');
  old.fields.set('Password', pv('old-secret'));
  db.remove(old); // ごみ箱へ

  writeFileSync(new URL(name, dir), new Uint8Array(await db.save()));
  return { id: Buffer.from(gh.uuid.id, 'base64').toString('base64url') };
}

const K = kdbxweb.Consts.KdfId;
const C = kdbxweb.Consts.CipherId;
const ids = {};
ids['argon2id-aes.kdbx'] = await make('argon2id-aes.kdbx', { kdf: K.Argon2id, cipher: C.Aes });
ids['argon2id-chacha20.kdbx'] = await make('argon2id-chacha20.kdbx', { kdf: K.Argon2id, cipher: C.ChaCha20 });
ids['argon2d-aes.kdbx'] = await make('argon2d-aes.kdbx', { kdf: K.Argon2d, cipher: C.Aes, parallelism: 2 });
ids['aeskdf-chacha20.kdbx'] = await make('aeskdf-chacha20.kdbx', { kdf: K.Aes, cipher: C.ChaCha20 });
// nagi-vault の画面が新しい保管庫に使う設定値（web/src/kdbx.ts の KDF_PARAMS）
ids['nagi-vault-default.kdbx'] = await make('nagi-vault-default.kdbx', { kdf: K.Argon2id, cipher: C.Aes, memoryKiB: 64 * 1024, iterations: 6, parallelism: 2 });
writeFileSync(new URL('ids.json', dir), JSON.stringify(ids, null, 2) + '\n');
