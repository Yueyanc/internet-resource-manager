import type { Account } from '@irm/api-client';

import type { TotpConfig } from './totp';
import { base64ToBytes, bytesToBase64, type RecoveryCodeEntry } from './vault-crypto';

const AAD_SHARE_V1 = 'irm-share-v1';

const encoder = new TextEncoder();
const decoder = new TextDecoder();

export interface SharedAccountPayload {
  v: 1;
  presetKey: string;
  platform: string;
  label: string;
  category: Account['category'];
  ecosystem: Account['ecosystem'];
  region: string;
  identifier: string;
  uid?: string;
  securityUrl?: string;
  phoneHint?: string;
  recoveryEmail?: string;
  notes?: string;
  shareNote?: string;
  password?: string;
  totp?: TotpConfig;
  recoveryCodes?: RecoveryCodeEntry[];
}

export class ShareDecryptError extends Error {
  constructor(message = 'Unable to decrypt shared account payload') {
    super(message);
    this.name = 'ShareDecryptError';
  }
}

function bytesToBase64Url(bytes: Uint8Array): string {
  return bytesToBase64(bytes).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/g, '');
}

function base64UrlToBytes(encoded: string): Uint8Array<ArrayBuffer> {
  const clean = encoded.trim().replace(/-/g, '+').replace(/_/g, '/');
  if (!clean || clean.length % 4 === 1) {
    throw new ShareDecryptError('Invalid share key format');
  }
  const pad = clean.length % 4 === 0 ? '' : '='.repeat(4 - (clean.length % 4));
  try {
    return base64ToBytes(clean + pad);
  }
  catch {
    throw new ShareDecryptError('Invalid share key encoding');
  }
}

function randomBytes(length: number): Uint8Array<ArrayBuffer> {
  const buf = new Uint8Array(length);
  crypto.getRandomValues(buf);
  return buf;
}

function concatBytes(a: Uint8Array, b: Uint8Array): Uint8Array<ArrayBuffer> {
  const out = new Uint8Array(a.length + b.length);
  out.set(a, 0);
  out.set(b, a.length);
  return out;
}

export async function encryptSharePayload(payload: SharedAccountPayload): Promise<{
  ciphertext: string;
  keyFragment: string;
}> {
  const rawKey = randomBytes(32);
  const iv = randomBytes(12);
  try {
    const key = await crypto.subtle.importKey(
      'raw',
      rawKey,
      { name: 'AES-GCM', length: 256 },
      false,
      ['encrypt'],
    );
    const plaintext = encoder.encode(JSON.stringify(payload));
    const encrypted = new Uint8Array(await crypto.subtle.encrypt(
      { name: 'AES-GCM', iv, additionalData: encoder.encode(AAD_SHARE_V1) },
      key,
      plaintext,
    ));
    return {
      ciphertext: bytesToBase64(concatBytes(iv, encrypted)),
      keyFragment: bytesToBase64Url(rawKey),
    };
  }
  finally {
    rawKey.fill(0);
  }
}

export async function decryptSharePayload(
  ciphertextBase64: string,
  keyFragment: string,
): Promise<SharedAccountPayload> {
  const rawKey = base64UrlToBytes(keyFragment);
  if (rawKey.length !== 32) {
    throw new ShareDecryptError('Invalid share key length');
  }

  let combined: Uint8Array<ArrayBuffer>;
  try {
    combined = base64ToBytes(ciphertextBase64);
  }
  catch {
    throw new ShareDecryptError('Malformed share ciphertext');
  }
  if (combined.length < 29) {
    throw new ShareDecryptError('Malformed share ciphertext');
  }

  const iv = combined.slice(0, 12);
  const cipher = combined.slice(12);

  try {
    const key = await crypto.subtle.importKey(
      'raw',
      rawKey,
      { name: 'AES-GCM', length: 256 },
      false,
      ['decrypt'],
    );
    const decrypted = await crypto.subtle.decrypt(
      { name: 'AES-GCM', iv, additionalData: encoder.encode(AAD_SHARE_V1) },
      key,
      cipher,
    );
    const parsed = JSON.parse(decoder.decode(decrypted)) as Partial<SharedAccountPayload>;
    if (parsed.v !== 1 || typeof parsed.platform !== 'string' || typeof parsed.identifier !== 'string') {
      throw new ShareDecryptError('Unsupported share payload schema');
    }
    return {
      v: 1,
      presetKey: typeof parsed.presetKey === 'string' ? parsed.presetKey : '',
      platform: parsed.platform,
      label: typeof parsed.label === 'string' ? parsed.label : '',
      category: parsed.category ?? 'other',
      ecosystem: parsed.ecosystem ?? 'overseas',
      region: typeof parsed.region === 'string' ? parsed.region : 'GLOBAL',
      identifier: parsed.identifier,
      uid: typeof parsed.uid === 'string' && parsed.uid ? parsed.uid : undefined,
      securityUrl: typeof parsed.securityUrl === 'string' && parsed.securityUrl ? parsed.securityUrl : undefined,
      phoneHint: typeof parsed.phoneHint === 'string' && parsed.phoneHint ? parsed.phoneHint : undefined,
      recoveryEmail: typeof parsed.recoveryEmail === 'string' && parsed.recoveryEmail ? parsed.recoveryEmail : undefined,
      notes: typeof parsed.notes === 'string' && parsed.notes ? parsed.notes : undefined,
      shareNote: typeof parsed.shareNote === 'string' && parsed.shareNote ? parsed.shareNote : undefined,
      password: typeof parsed.password === 'string' && parsed.password ? parsed.password : undefined,
      totp: parsed.totp,
      recoveryCodes: Array.isArray(parsed.recoveryCodes) ? parsed.recoveryCodes : undefined,
    };
  }
  catch (err) {
    if (err instanceof ShareDecryptError) throw err;
    throw new ShareDecryptError('Invalid share key or corrupted payload');
  }
  finally {
    rawKey.fill(0);
  }
}
