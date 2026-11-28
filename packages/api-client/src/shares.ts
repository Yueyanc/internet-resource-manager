import { queryOptions } from '@tanstack/react-query';
import { z } from 'zod';

import { request } from './client';

export const shareStatusSchema = z.enum(['active', 'expired', 'revoked', 'exhausted']);

export const accountShareSchema = z.object({
  id: z.string(),
  accountId: z.string(),
  label: z.string(),
  status: shareStatusSchema,
  requiresPasscode: z.boolean(),
  hasPassword: z.boolean(),
  hasTotp: z.boolean(),
  hasRecoveryCodes: z.boolean(),
  maxViews: z.number().int().nonnegative(),
  viewCount: z.number().int().nonnegative(),
  expiresAt: z.string(),
  revokedAt: z.string(),
  lastAccessedAt: z.string(),
  createdAt: z.string(),
});

export const createAccountShareResponseSchema = z.object({
  share: accountShareSchema,
  shareToken: z.string(),
});

export const publicShareMetaSchema = z.object({
  status: shareStatusSchema,
  requiresPasscode: z.boolean(),
  hasPassword: z.boolean(),
  hasTotp: z.boolean(),
  hasRecoveryCodes: z.boolean(),
  maxViews: z.number().int().nonnegative(),
  viewCount: z.number().int().nonnegative(),
  expiresAt: z.string(),
  createdAt: z.string(),
});

export const publicShareRevealSchema = z.object({
  ciphertext: z.string(),
  hasPassword: z.boolean(),
  hasTotp: z.boolean(),
  hasRecoveryCodes: z.boolean(),
  maxViews: z.number().int().nonnegative(),
  viewCount: z.number().int().nonnegative(),
  expiresAt: z.string(),
  createdAt: z.string(),
});

export type ShareStatus = z.infer<typeof shareStatusSchema>;
export type AccountShare = z.infer<typeof accountShareSchema>;
export type CreateAccountShareResponse = z.infer<typeof createAccountShareResponseSchema>;
export type PublicShareMeta = z.infer<typeof publicShareMetaSchema>;
export type PublicShareReveal = z.infer<typeof publicShareRevealSchema>;

export interface CreateAccountShareInput {
  label?: string;
  ciphertext: string;
  expiresInSeconds: number;
  maxViews?: number;
  passcode?: string;
  hasPassword: boolean;
  hasTotp: boolean;
  hasRecoveryCodes: boolean;
}

export function accountSharesOptions(accountId: string) {
  return queryOptions({
    queryKey: ['account-shares', accountId],
    queryFn: ({ signal }) =>
      request(
        `/accounts/${encodeURIComponent(accountId)}/shares`,
        z.object({ items: z.array(accountShareSchema) }),
        { signal },
      ),
    retry: false,
  });
}

export function createAccountShare(accountId: string, input: CreateAccountShareInput) {
  return request(
    `/accounts/${encodeURIComponent(accountId)}/shares`,
    createAccountShareResponseSchema,
    {
      method: 'POST',
      body: JSON.stringify({
        label: input.label ?? '',
        ciphertext: input.ciphertext,
        expiresInSeconds: input.expiresInSeconds,
        maxViews: input.maxViews ?? 0,
        passcode: input.passcode ?? '',
        hasPassword: input.hasPassword,
        hasTotp: input.hasTotp,
        hasRecoveryCodes: input.hasRecoveryCodes,
      }),
    },
  );
}

export function revokeAccountShare(shareId: string) {
  return request(`/shares/${encodeURIComponent(shareId)}/revoke`, accountShareSchema, {
    method: 'POST',
  });
}

export function deleteAccountShare(shareId: string) {
  return request(`/shares/${encodeURIComponent(shareId)}`, z.object({ deleted: z.literal(true) }), {
    method: 'DELETE',
  });
}

export function getPublicShareMeta(token: string, signal?: AbortSignal) {
  return request(`/shares/${encodeURIComponent(token)}`, publicShareMetaSchema, { signal });
}

export function revealPublicShare(token: string, passcode?: string) {
  return request(`/shares/${encodeURIComponent(token)}/reveal`, publicShareRevealSchema, {
    method: 'POST',
    body: JSON.stringify(passcode ? { passcode } : {}),
  });
}
