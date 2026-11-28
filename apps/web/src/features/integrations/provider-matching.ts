import type { SyncStats } from '@irm/api-client';

export type CloudSyncProviderKey
  = | 'cloudflare'
    | 'tailscale'
    | 'zerotier'
    | 'aliyun'
    | 'tencent'
    | 'hetzner'
    | 'digitalocean'
    | 'vultr'
    | 'linode'
    | 'bandwagon'
    | 'porkbun'
    | 'spaceship'
    | 'dynadot'
    | 'namesilo'
    | 'vercel'
    | 'tikhub'
    | 'openrouter'
    | 'deepseek'
    | 'ai_302'
    | 'new_api'
    | 'apify'
    | 'firecrawl'
    | 'github';

export interface ProviderBriefMeta {
  key: CloudSyncProviderKey;
  zh: string;
  en: string;
  color: string;
}

export const PROVIDER_BRIEFS: Record<CloudSyncProviderKey, ProviderBriefMeta> = {
  cloudflare: { key: 'cloudflare', zh: 'Cloudflare', en: 'Cloudflare', color: '#f6821f' },
  tailscale: { key: 'tailscale', zh: 'Tailscale', en: 'Tailscale', color: '#2563eb' },
  zerotier: { key: 'zerotier', zh: 'ZeroTier', en: 'ZeroTier', color: '#f59e0b' },
  aliyun: { key: 'aliyun', zh: '阿里云', en: 'Alibaba Cloud', color: '#ff6a00' },
  tencent: { key: 'tencent', zh: '腾讯云', en: 'Tencent Cloud', color: '#0052d9' },
  hetzner: { key: 'hetzner', zh: 'Hetzner', en: 'Hetzner', color: '#d50c2d' },
  digitalocean: { key: 'digitalocean', zh: 'DigitalOcean', en: 'DigitalOcean', color: '#0080ff' },
  vultr: { key: 'vultr', zh: 'Vultr', en: 'Vultr', color: '#007bfc' },
  linode: { key: 'linode', zh: 'Linode', en: 'Linode (Akamai)', color: '#00b159' },
  bandwagon: { key: 'bandwagon', zh: '搬瓦工', en: 'BandwagonHost', color: '#0284c7' },
  porkbun: { key: 'porkbun', zh: 'Porkbun', en: 'Porkbun', color: '#ec4899' },
  spaceship: { key: 'spaceship', zh: 'Spaceship', en: 'Spaceship', color: '#4f46e5' },
  dynadot: { key: 'dynadot', zh: 'Dynadot', en: 'Dynadot', color: '#0ea5e9' },
  namesilo: { key: 'namesilo', zh: 'NameSilo', en: 'NameSilo', color: '#0284c7' },
  vercel: { key: 'vercel', zh: 'Vercel', en: 'Vercel', color: '#171717' },
  tikhub: { key: 'tikhub', zh: 'TikHub', en: 'TikHub', color: '#0891b2' },
  openrouter: { key: 'openrouter', zh: 'OpenRouter', en: 'OpenRouter', color: '#6366f1' },
  deepseek: { key: 'deepseek', zh: 'DeepSeek', en: 'DeepSeek API', color: '#4d6bfe' },
  ai_302: { key: 'ai_302', zh: '302.AI', en: '302.AI', color: '#f59e0b' },
  new_api: { key: 'new_api', zh: 'New API 中转', en: 'New API / One API', color: '#10b981' },
  apify: { key: 'apify', zh: 'Apify', en: 'Apify', color: '#00c853' },
  firecrawl: { key: 'firecrawl', zh: 'Firecrawl', en: 'Firecrawl', color: '#f97316' },
  github: { key: 'github', zh: 'GitHub', en: 'GitHub', color: '#24292f' },
};

export function resolveDomainSyncProvider(input: {
  presetKey?: string;
  registrar?: string;
  dnsProvider?: string;
}): CloudSyncProviderKey | null {
  const pk = (input.presetKey ?? '').trim().toLowerCase();
  switch (pk) {
    case 'cloudflare':
      return 'cloudflare';
    case 'porkbun':
      return 'porkbun';
    case 'spaceship':
      return 'spaceship';
    case 'dynadot':
      return 'dynadot';
    case 'namesilo':
      return 'namesilo';
    case 'aliyun':
    case 'aliyun_wanwang':
      return 'aliyun';
    case 'tencent':
    case 'tencent_dnspod':
    case 'dnspod':
      return 'tencent';
    case 'vercel':
    case 'vercel_domains':
      return 'vercel';
    case 'digitalocean':
    case 'digitalocean_dns':
      return 'digitalocean';
    case 'vultr':
      return 'vultr';
    case 'linode':
      return 'linode';
  }

  const hay = `${input.registrar ?? ''} ${input.dnsProvider ?? ''}`.toLowerCase();
  if (hay.includes('cloudflare')) return 'cloudflare';
  if (hay.includes('porkbun')) return 'porkbun';
  if (hay.includes('spaceship')) return 'spaceship';
  if (hay.includes('dynadot')) return 'dynadot';
  if (hay.includes('namesilo')) return 'namesilo';
  if (hay.includes('阿里云') || hay.includes('万网') || hay.includes('aliyun') || hay.includes('alibaba') || hay.includes('alidns')) return 'aliyun';
  if (hay.includes('腾讯云') || hay.includes('dnspod') || hay.includes('tencent')) return 'tencent';
  if (hay.includes('vercel')) return 'vercel';
  if (hay.includes('digitalocean')) return 'digitalocean';
  if (hay.includes('vultr')) return 'vultr';
  if (hay.includes('linode') || hay.includes('akamai')) return 'linode';
  return null;
}

export function resolveServerSyncProvider(input: {
  presetKey?: string;
  provider?: string;
}): CloudSyncProviderKey | null {
  const pk = (input.presetKey ?? '').trim().toLowerCase();
  switch (pk) {
    case 'bandwagon':
      return 'bandwagon';
    case 'hetzner':
      return 'hetzner';
    case 'digitalocean':
      return 'digitalocean';
    case 'vultr':
      return 'vultr';
    case 'linode':
      return 'linode';
    case 'aliyun':
      return 'aliyun';
    case 'tencent':
    case 'tencent_cloud':
      return 'tencent';
    case 'zerotier':
      return 'zerotier';
    case 'tailscale':
    case 'mac_mini':
    case 'synology':
    case 'unraid':
    case 'proxmox':
      return 'tailscale';
  }

  const hay = (input.provider ?? '').toLowerCase();
  if (hay.includes('搬瓦工') || hay.includes('bandwagon') || hay.includes('bwh')) return 'bandwagon';
  if (hay.includes('hetzner')) return 'hetzner';
  if (hay.includes('digitalocean')) return 'digitalocean';
  if (hay.includes('vultr')) return 'vultr';
  if (hay.includes('linode') || hay.includes('akamai')) return 'linode';
  if (hay.includes('阿里云') || hay.includes('aliyun') || hay.includes('alibaba')) return 'aliyun';
  if (hay.includes('腾讯云') || hay.includes('tencent') || hay.includes('lighthouse')) return 'tencent';
  if (hay.includes('zerotier')) return 'zerotier';
  if (hay.includes('tailscale')) return 'tailscale';
  return null;
}

export function resolveIpSyncProvider(input: {
  presetKey?: string;
  provider?: string;
}): CloudSyncProviderKey | null {
  const pk = (input.presetKey ?? '').trim().toLowerCase();
  switch (pk) {
    case 'tailscale':
      return 'tailscale';
    case 'zerotier':
      return 'zerotier';
    case 'hetzner':
      return 'hetzner';
    case 'digitalocean':
      return 'digitalocean';
    case 'vultr':
      return 'vultr';
    case 'linode':
      return 'linode';
    case 'bandwagon':
      return 'bandwagon';
    case 'aliyun':
    case 'aliyun_eip':
      return 'aliyun';
    case 'tencent':
    case 'tencent_cloud':
      return 'tencent';
  }

  const hay = (input.provider ?? '').toLowerCase();
  if (hay.includes('tailscale')) return 'tailscale';
  if (hay.includes('zerotier')) return 'zerotier';
  if (hay.includes('hetzner')) return 'hetzner';
  if (hay.includes('digitalocean')) return 'digitalocean';
  if (hay.includes('vultr')) return 'vultr';
  if (hay.includes('linode') || hay.includes('akamai')) return 'linode';
  if (hay.includes('搬瓦工') || hay.includes('bandwagon') || hay.includes('bwh')) return 'bandwagon';
  if (hay.includes('阿里云') || hay.includes('aliyun') || hay.includes('alibaba')) return 'aliyun';
  if (hay.includes('腾讯云') || hay.includes('tencent')) return 'tencent';
  return null;
}

export function resolveAccountSyncProvider(input: {
  presetKey?: string;
  platform?: string;
  securityUrl?: string;
}): CloudSyncProviderKey | null {
  const pk = (input.presetKey ?? '').trim().toLowerCase();
  switch (pk) {
    case 'tikhub':
      return 'tikhub';
    case 'openrouter':
      return 'openrouter';
    case 'deepseek':
      return 'deepseek';
    case 'ai_302':
      return 'ai_302';
    case 'new_api':
    case 'aihubmix':
      return 'new_api';
    case 'apify':
      return 'apify';
    case 'firecrawl':
      return 'firecrawl';
    case 'github':
      return 'github';
    case 'vultr':
      return 'vultr';
    case 'namesilo':
      return 'namesilo';
    case 'dynadot':
      return 'dynadot';
    case 'cloudflare':
    case 'cloudflare_account':
      return 'cloudflare';
    case 'aliyun':
    case 'aliyun_account':
      return 'aliyun';
    case 'tencent':
    case 'tencent_cloud_account':
      return 'tencent';
  }

  const hay = `${input.platform ?? ''} ${input.securityUrl ?? ''}`.toLowerCase();
  if (hay.includes('tikhub')) return 'tikhub';
  if (hay.includes('openrouter')) return 'openrouter';
  if (hay.includes('deepseek') || hay.includes('深度求索')) return 'deepseek';
  if (hay.includes('302.ai') || hay.includes('302ai')) return 'ai_302';
  if (hay.includes('aihubmix') || hay.includes('new api') || hay.includes('newapi') || hay.includes('one api') || hay.includes('oneapi') || hay.includes('voapi') || hay.includes('中转')) {
    return 'new_api';
  }
  if (hay.includes('apify')) return 'apify';
  if (hay.includes('firecrawl')) return 'firecrawl';
  if (hay.includes('github')) return 'github';
  if (hay.includes('vultr')) return 'vultr';
  if (hay.includes('dynadot')) return 'dynadot';
  if (hay.includes('namesilo')) return 'namesilo';
  return null;
}

export function formatQuotaAmount(amount: number, unit: string): string {
  const u = unit.trim().toUpperCase();
  const sign = amount < 0 ? '-' : '';
  const abs = Math.abs(amount);
  if (u === 'USD' || u === '') {
    return `${sign}$${abs.toFixed(2)}`;
  }
  if (u === 'CNY' || u === 'RMB') {
    return `${sign}¥${abs.toFixed(2)}`;
  }
  if (u === 'EUR') {
    return `${sign}€${abs.toFixed(2)}`;
  }
  if (u === 'CREDITS' || u === 'CREDIT') {
    return `${sign}${Math.round(abs).toLocaleString('en-US')} Credits`;
  }
  return `${sign}${abs.toFixed(2)} ${u}`.trim();
}

export function evaluateQuotaSeverity(stats: SyncStats, thresholdUsd = 5): 'danger' | 'warn' | 'ok' {
  if (stats.accountDisabled) return 'danger';
  if (!stats.balanceKnown) return 'ok';
  if (stats.quotaBalance <= 0) return 'danger';
  if (thresholdUsd <= 0) return 'ok';

  const u = stats.quotaUnit.trim().toUpperCase();
  let limit = thresholdUsd;
  if (u === 'CNY' || u === 'RMB') limit = thresholdUsd * 7;
  else if (u === 'CREDITS' || u === 'CREDIT') limit = thresholdUsd * 20;

  return stats.quotaBalance <= limit ? 'warn' : 'ok';
}
