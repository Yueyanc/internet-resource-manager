import { describe, expect, it } from 'vitest';

import {
  decryptSharePayload,
  encryptSharePayload,
  type SharedAccountPayload,
  ShareDecryptError,
} from './share-crypto';

describe('zero-knowledge account share crypto', () => {
  it('round-trips full sensitive payload with URL-safe key fragment', async () => {
    const payload: SharedAccountPayload = {
      v: 1,
      presetKey: 'github',
      platform: 'GitHub',
      label: '项目协作号',
      category: 'dev_cloud',
      ecosystem: 'overseas',
      region: 'GLOBAL',
      identifier: 'team@example.invalid',
      uid: 'uid-9001',
      securityUrl: 'https://github.com/settings/security',
      shareNote: '仅用于今天发版登录',
      password: 'S3cure!Password#2026',
      totp: {
        secret: 'JBSWY3DPEHPK3PXP',
        digits: 6,
        period: 30,
        algorithm: 'SHA1',
      },
      recoveryCodes: [
        { code: 'ABCD-1111', used: false },
        { code: 'EFGH-2222', used: true },
      ],
    };

    const { ciphertext, keyFragment } = await encryptSharePayload(payload);

    // Key fragment must be URL-safe base64 (43 chars for 32 bytes without padding)
    expect(keyFragment).toMatch(/^[A-Za-z0-9_-]{43}$/);

    const decrypted = await decryptSharePayload(ciphertext, keyFragment);
    expect(decrypted).toEqual(payload);
  });

  it('rejects wrong key fragment or tampered ciphertext', async () => {
    const payload: SharedAccountPayload = {
      v: 1,
      presetKey: 'openai_account',
      platform: 'OpenAI',
      label: '',
      category: 'ai_productivity',
      ecosystem: 'overseas',
      region: 'US',
      identifier: 'user@example.invalid',
      password: 'top-secret-password',
    };

    const { ciphertext, keyFragment } = await encryptSharePayload(payload);
    const other = await encryptSharePayload(payload);

    await expect(decryptSharePayload(ciphertext, other.keyFragment)).rejects.toBeInstanceOf(ShareDecryptError);
    await expect(decryptSharePayload(ciphertext, 'too-short')).rejects.toBeInstanceOf(ShareDecryptError);

    // Flip a character in the ciphertext
    const flipped = `${ciphertext.slice(0, -2)}${ciphertext.endsWith('AA') ? 'BB' : 'AA'}`;
    await expect(decryptSharePayload(flipped, keyFragment)).rejects.toBeInstanceOf(ShareDecryptError);
  });
});
