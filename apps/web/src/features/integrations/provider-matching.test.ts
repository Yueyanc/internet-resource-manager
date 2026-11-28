import { syncStatsSchema } from '@irm/api-client';
import { describe, expect, it } from 'vitest';

import {
  evaluateQuotaSeverity,
  formatQuotaAmount,
  PROVIDER_BRIEFS,
  resolveAccountSyncProvider,
  resolveDomainSyncProvider,
  resolveIpSyncProvider,
  resolveServerSyncProvider,
} from './provider-matching';

describe('provider-matching', () => {
  it('registers all 23 cloud sync and API quota providers', () => {
    expect(Object.keys(PROVIDER_BRIEFS)).toHaveLength(23);
  });

  it('resolves domain, server, IP, and account sync providers accurately', () => {
    expect(resolveDomainSyncProvider({ presetKey: 'dynadot' })).toBe('dynadot');
    expect(resolveDomainSyncProvider({ registrar: 'NameSilo LLC' })).toBe('namesilo');
    expect(resolveDomainSyncProvider({ dnsProvider: 'Vultr DNS' })).toBe('vultr');

    expect(resolveServerSyncProvider({ presetKey: 'vultr' })).toBe('vultr');
    expect(resolveServerSyncProvider({ provider: 'Akamai Linode' })).toBe('linode');
    expect(resolveServerSyncProvider({ provider: 'ZeroTier Mesh' })).toBe('zerotier');

    expect(resolveIpSyncProvider({ presetKey: 'zerotier' })).toBe('zerotier');
    expect(resolveIpSyncProvider({ provider: 'Vultr High Frequency' })).toBe('vultr');

    expect(resolveAccountSyncProvider({ presetKey: 'openrouter' })).toBe('openrouter');
    expect(resolveAccountSyncProvider({ presetKey: 'deepseek' })).toBe('deepseek');
    expect(resolveAccountSyncProvider({ presetKey: 'aihubmix' })).toBe('new_api');
    expect(resolveAccountSyncProvider({ platform: 'TikHub 主力' })).toBe('tikhub');
    expect(resolveAccountSyncProvider({ platform: '302.AI' })).toBe('ai_302');
    expect(resolveAccountSyncProvider({ platform: 'Firecrawl' })).toBe('firecrawl');
    expect(resolveAccountSyncProvider({ platform: 'GitHub' })).toBe('github');
  });

  it('formats quota amounts and evaluates low-balance severity across currencies and credits', () => {
    expect(formatQuotaAmount(19.85, 'USD')).toBe('$19.85');
    expect(formatQuotaAmount(86.4, 'CNY')).toBe('¥86.40');
    expect(formatQuotaAmount(2450, 'CREDITS')).toBe('2,450 Credits');

    const healthy = syncStatsSchema.parse({ balanceKnown: true, quotaBalance: 25, quotaUnit: 'USD' });
    const lowCny = syncStatsSchema.parse({ balanceKnown: true, quotaBalance: 18, quotaUnit: 'CNY' });
    const depleted = syncStatsSchema.parse({ balanceKnown: true, quotaBalance: 0, quotaUnit: 'CREDITS' });

    expect(evaluateQuotaSeverity(healthy, 5)).toBe('ok');
    expect(evaluateQuotaSeverity(lowCny, 5)).toBe('warn');
    expect(evaluateQuotaSeverity(depleted, 5)).toBe('danger');
  });
});
