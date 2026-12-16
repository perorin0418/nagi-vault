// Lambda のエントリポイント
import { S3Client } from '@aws-sdk/client-s3';
import { createS3Store } from './s3-store.js';
import { createHandler } from './vault.js';

const bucket = process.env['VAULT_BUCKET'];
if (!bucket) throw new Error('VAULT_BUCKET is not set');

// 読み取りだけを許すアプリクライアントの ID（カンマ区切り。nagi-bastion 用）
const readOnlyClientIds = (process.env['READ_ONLY_CLIENT_IDS'] ?? '').split(',').map((s) => s.trim()).filter(Boolean);

export const handler = createHandler(createS3Store(new S3Client({}), bucket), undefined, { readOnlyClientIds });
