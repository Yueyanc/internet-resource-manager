import { existsSync, readFileSync } from 'node:fs';
import path from 'node:path';

import { describe, expect, it } from 'vitest';

import { accountPresets, filterAccountPresets, findAccountPreset, resolveAccountPreset } from './account-presets';

describe('accountPresets', () => {
  it('bundles a valid local SVG brand asset and valid URLs for every account preset', () => {
    expect(accountPresets.length).toBeGreaterThanOrEqual(35);
    const seen = new Set<string>();
    for (const preset of accountPresets) {
      expect(seen.has(preset.key)).toBe(false);
      seen.add(preset.key);
      const accountSvg = path.resolve(import.meta.dirname, `../assets/brands/${preset.iconKey}.svg`);
      const sharedSvg = path.resolve(import.meta.dirname, `../../subscriptions/assets/brands/${preset.iconKey}.svg`);
      const domainSvg = path.resolve(import.meta.dirname, `../../domains/assets/brands/${preset.iconKey}.svg`);
      const target = existsSync(accountSvg) ? accountSvg : existsSync(sharedSvg) ? sharedSvg : domainSvg;
      expect(existsSync(target), `Missing SVG for ${preset.key} (${preset.iconKey})`).toBe(true);
      const content = readFileSync(target, 'utf8');
      expect(content).toContain('<svg');
      expect(content).toContain('xmlns="http://www.w3.org/2000/svg"');
      if (preset.securityUrl) {
        const parsed = new URL(preset.securityUrl);
        expect(['http:', 'https:']).toContain(parsed.protocol);
        expect(parsed.username).toBe('');
      }
    }
  });

  it('supports instant search across domestic & global names, aliases, and pinyin initials', () => {
    expect(filterAccountPresets('小红书', 'popular').map(item => item.key)).toContain('xiaohongshu');
    expect(filterAccountPresets('xhs', 'popular').map(item => item.key)).toContain('xiaohongshu');
    expect(filterAccountPresets('gv', 'popular').map(item => item.key)).toContain('google_voice');
    expect(filterAccountPresets('美区', 'popular').map(item => item.key)).toContain('apple');
    expect(filterAccountPresets('163', 'popular').map(item => item.key)).toContain('netease_mail');
    expect(filterAccountPresets('tikhub', 'popular').map(item => item.key)).toContain('tikhub');
    expect(filterAccountPresets('deepseek', 'popular').map(item => item.key)).toContain('deepseek');
    expect(filterAccountPresets('社媒数据', 'popular').map(item => item.key)).toContain('tikhub');
    expect(filterAccountPresets('中转', 'popular').map(item => item.key)).toContain('new_api');
    expect(filterAccountPresets('', 'api_platform').map(item => item.key)).toEqual(
      expect.arrayContaining(['tikhub', 'openrouter', 'deepseek', 'siliconflow', 'ai_302', 'rapidapi', 'new_api']),
    );
  });

  it('resolves explicit preset keys first and falls back to recognizable platform names', () => {
    expect(resolveAccountPreset({ presetKey: 'wechat', platform: '主力通讯' })?.key).toBe('wechat');
    expect(resolveAccountPreset({ presetKey: '', platform: 'Apple ID' })?.key).toBe('apple');
    expect(resolveAccountPreset({ presetKey: '', platform: 'Proton Mail' })?.key).toBe('proton');
    expect(resolveAccountPreset({ presetKey: '', platform: 'TikHub 爬虫主力' })?.key).toBe('tikhub');
    expect(resolveAccountPreset({ presetKey: '', platform: 'OpenRouter' })?.key).toBe('openrouter');
    expect(resolveAccountPreset({ presetKey: '', platform: 'DeepSeek 开放平台' })?.key).toBe('deepseek');
    expect(resolveAccountPreset({ presetKey: '', platform: 'Vultr VPS' })?.key).toBe('vultr');
    expect(resolveAccountPreset({ presetKey: '', platform: 'NameSilo' })?.key).toBe('namesilo');
    expect(resolveAccountPreset({ presetKey: '', platform: '硅基流动' })?.key).toBe('siliconflow');
    expect(resolveAccountPreset({ presetKey: '', platform: 'One API 公益站' })?.key).toBe('new_api');
    expect(resolveAccountPreset({ presetKey: '', platform: 'Private Intranet SSO' })).toBeUndefined();
    expect(findAccountPreset('gmail')?.platform.zh).toBe('Gmail');
    expect(findAccountPreset('tikhub')?.category).toBe('api_platform');
  });
});
