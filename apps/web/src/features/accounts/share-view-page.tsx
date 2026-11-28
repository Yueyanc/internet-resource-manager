import { ApiError, getPublicShareMeta, type PublicShareMeta, revealPublicShare } from '@irm/api-client';
import { useMutation, useQuery } from '@tanstack/react-query';
import { useParams } from '@tanstack/react-router';
import { Alert, App, Button, Card, Input } from 'antd';
import dayjs from 'dayjs';
import {
  ArrowUpRight,
  Ban,
  Check,
  Clock,
  Copy,
  Eye,
  EyeOff,
  KeyRound,
  LockKeyhole,
  ShieldAlert,
  ShieldCheck,
  TimerOff,
} from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';

import { usePreferences } from '../../app/preferences-context';
import { ColorModeButton, LanguageSwitcher } from '../../shared/appearance-controls';
import { BrandLogo } from '../../shared/brand-logo';
import { errorMessage } from '../../shared/errors';
import { Loading } from '../../shared/feedback';
import { AccountMark } from './components/account-mark';
import { TotpLiveBadge } from './components/totp-live-badge';
import { decryptSharePayload, type SharedAccountPayload } from './vault/share-crypto';

function formatCountdown(ms: number): string {
  const totalSec = Math.max(0, Math.floor(ms / 1000));
  const days = Math.floor(totalSec / 86400);
  const hours = Math.floor((totalSec % 86400) / 3600);
  const mins = Math.floor((totalSec % 3600) / 60);
  const secs = totalSec % 60;
  const hh = String(hours).padStart(2, '0');
  const mm = String(mins).padStart(2, '0');
  const ss = String(secs).padStart(2, '0');
  if (days > 0) return `${days}d ${hh}:${mm}:${ss}`;
  return `${hh}:${mm}:${ss}`;
}

export function ShareViewPage() {
  const { t, locale } = usePreferences();
  const { message } = App.useApp();
  const params = useParams({ strict: false }) as { token?: string };
  const token = (params.token ?? '').trim();

  const [keyFragment] = useState<string>(() => {
    if (typeof window === 'undefined') return '';
    return window.location.hash.replace(/^#/, '').trim();
  });
  const [passcode, setPasscode] = useState('');
  const [payload, setPayload] = useState<SharedAccountPayload | null>(null);
  const [revealedMeta, setRevealedMeta] = useState<{
    expiresAt: string;
    maxViews: number;
    viewCount: number;
  } | null>(null);
  const [decryptError, setDecryptError] = useState<string | null>(null);
  const [expiredLocally, setExpiredLocally] = useState(false);
  const [remainingMs, setRemainingMs] = useState<number | null>(null);
  const [revealPassword, setRevealPassword] = useState(false);
  const [copiedKey, setCopiedKey] = useState<string | null>(null);
  const autoRevealedRef = useRef(false);

  const webCryptoAvailable = typeof window !== 'undefined' && Boolean(window.crypto?.subtle);

  const metaQuery = useQuery<PublicShareMeta>({
    queryKey: ['public-share-meta', token],
    queryFn: ({ signal }) => getPublicShareMeta(token, signal),
    enabled: Boolean(token && keyFragment && webCryptoAvailable),
    retry: false,
  });

  const revealMutation = useMutation({
    mutationFn: async (enteredPasscode?: string) => {
      const res = await revealPublicShare(token, enteredPasscode);
      const decrypted = await decryptSharePayload(res.ciphertext, keyFragment);
      return { res, decrypted };
    },
    onSuccess: ({ res, decrypted }) => {
      setDecryptError(null);
      setPayload(decrypted);
      setRevealedMeta({
        expiresAt: res.expiresAt,
        maxViews: res.maxViews,
        viewCount: res.viewCount,
      });
    },
    onError: (err) => {
      if (err instanceof ApiError) {
        setDecryptError(errorMessage(err, locale));
        return;
      }
      setDecryptError(t('无法解密分享内容，请确认链接末尾 # 后的完整密钥未被截断。'));
    },
  });

  const triggerReveal = useCallback((enteredPasscode?: string) => {
    setDecryptError(null);
    revealMutation.mutate(enteredPasscode);
  }, [revealMutation]);

  // Auto-reveal immediately only when no passcode is required and view count is unlimited.
  useEffect(() => {
    if (
      !metaQuery.data
      || metaQuery.data.status !== 'active'
      || metaQuery.data.requiresPasscode
      || metaQuery.data.maxViews > 0
      || payload
      || autoRevealedRef.current
    ) {
      return;
    }
    autoRevealedRef.current = true;
    triggerReveal();
  }, [metaQuery.data, payload, triggerReveal]);

  const activeExpiresAt = revealedMeta?.expiresAt ?? metaQuery.data?.expiresAt ?? '';

  // Live expiry countdown; automatically wipes decrypted secrets from memory when expired.
  useEffect(() => {
    if (!activeExpiresAt) return undefined;
    const expiryMs = dayjs(activeExpiresAt).valueOf();
    if (!Number.isFinite(expiryMs)) return undefined;

    const tick = () => {
      const diff = expiryMs - Date.now();
      if (diff <= 0) {
        setRemainingMs(0);
        setExpiredLocally(true);
        setPayload(null);
        return;
      }
      setRemainingMs(diff);
    };
    tick();
    const timer = window.setInterval(tick, 1000);
    return () => window.clearInterval(timer);
  }, [activeExpiresAt]);

  const copyField = async (key: string, text: string, toast: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setCopiedKey(key);
      window.setTimeout(() => setCopiedKey(prev => (prev === key ? null : prev)), 1800);
      void message.success(toast);
    }
    catch {
      /* Ignore clipboard denial. */
    }
  };

  const title = useMemo(() => {
    if (!payload) return '';
    return payload.label ? `${payload.platform} · ${payload.label}` : payload.platform;
  }, [payload]);

  const renderTerminalCard = (
    icon: React.ReactNode,
    heading: string,
    description: string,
    tone: 'danger' | 'warn' = 'warn',
  ) => (
    <Card className="share-view-panel">
      <div className="share-terminal-state">
        <span className={`share-terminal-icon ${tone === 'danger' ? 'is-danger' : 'is-warn'}`}>
          {icon}
        </span>
        <h1>{heading}</h1>
        <p>{description}</p>
      </div>
    </Card>
  );

  let content: React.ReactNode;

  if (!webCryptoAvailable) {
    content = renderTerminalCard(
      <ShieldAlert size={24} />,
      t('需要安全上下文以解密'),
      t('端到端加密分享依赖浏览器的 Web Crypto 接口，请通过 HTTPS 或 localhost 打开此链接。'),
      'danger',
    );
  }
  else if (!token || !keyFragment) {
    content = renderTerminalCard(
      <ShieldAlert size={24} />,
      t('分享链接不完整'),
      t('链接缺少末尾 # 后的解密密钥片段。由于服务端不存储解密密钥，请向分享者重新获取完整链接。'),
      'danger',
    );
  }
  else if (expiredLocally) {
    content = renderTerminalCard(
      <TimerOff size={24} />,
      t('分享已过期'),
      t('该临时分享链接已到达有效期限，当前页面中的敏感凭据已自动清除。'),
      'warn',
    );
  }
  else if (metaQuery.isPending) {
    content = (
      <Card className="share-view-panel">
        <Loading />
      </Card>
    );
  }
  else if (metaQuery.isError) {
    const errCode = metaQuery.error instanceof ApiError ? metaQuery.error.code : '';
    content = renderTerminalCard(
      <ShieldAlert size={24} />,
      errCode === 'share_not_found' ? t('分享链接不存在') : t('无法读取分享信息'),
      errorMessage(metaQuery.error, locale),
      'danger',
    );
  }
  else if (metaQuery.data.status === 'revoked') {
    content = renderTerminalCard(
      <Ban size={24} />,
      t('分享链接已被撤销'),
      t('分享者已主动收回访问权限，该链接不再有效。'),
      'danger',
    );
  }
  else if (metaQuery.data.status === 'expired') {
    content = renderTerminalCard(
      <TimerOff size={24} />,
      t('分享链接已过期'),
      t('该临时分享已超出设定的有效期限，无法继续查看凭据。'),
      'warn',
    );
  }
  else if (metaQuery.data.status === 'exhausted') {
    content = renderTerminalCard(
      <EyeOff size={24} />,
      t('查看次数已用尽'),
      t('该分享链接已达到分享者设定的最大查看次数上限。'),
      'warn',
    );
  }
  else if (!payload) {
    const meta = metaQuery.data;
    const remainingViews = meta.maxViews > 0 ? Math.max(0, meta.maxViews - meta.viewCount) : null;
    content = (
      <Card className="share-view-panel">
        <span className="auth-lock"><LockKeyhole size={23} strokeWidth={1.6} /></span>
        <h1>{t('临时账号凭据分享')}</h1>
        <p>
          {meta.requiresPasscode
            ? t('此端到端加密分享受访问提取码保护，请输入提取码以在本地浏览器解密查看。')
            : meta.maxViews > 0
              ? t('点击下方按钮解密查看账号凭据。本次查看将消耗 1 次访问额度（剩余 {count} 次）。', { count: remainingViews ?? 0 })
              : t('正在本地解密账号凭据…')}
        </p>

        <div className="share-preview-pills">
          {meta.hasPassword && <span className="account-meta-pill is-safe">{t('含账号密码')}</span>}
          {meta.hasTotp && <span className="account-meta-pill is-safe">{t('含实时 2FA 动态码')}</span>}
          {meta.hasRecoveryCodes && <span className="account-meta-pill">{t('含恢复码')}</span>}
          {remainingMs !== null && (
            <span className="account-meta-pill">
              <Clock size={11.5} />
              <span>{t('剩余 {time}', { time: formatCountdown(remainingMs) })}</span>
            </span>
          )}
        </div>

        {decryptError && (
          <Alert type="error" showIcon className="mb-4" title={decryptError} />
        )}

        {meta.requiresPasscode
          ? (
              <form
                onSubmit={(e) => {
                  e.preventDefault();
                  triggerReveal(passcode);
                }}
                className="flex flex-col gap-3"
              >
                <Input.Password
                  size="large"
                  value={passcode}
                  onChange={e => setPasscode(e.target.value)}
                  placeholder={t('请输入访问提取码')}
                  prefix={<KeyRound size={15} className="text-gray-400" />}
                  autoComplete="off"
                />
                <Button
                  type="primary"
                  size="large"
                  block
                  htmlType="submit"
                  loading={revealMutation.isPending}
                  disabled={!passcode.trim()}
                >
                  {t('验证并解密查看')}
                </Button>
              </form>
            )
          : (
              <Button
                type="primary"
                size="large"
                block
                loading={revealMutation.isPending}
                icon={<LockKeyhole size={16} />}
                onClick={() => triggerReveal()}
              >
                {t('解密并查看凭据')}
              </Button>
            )}
      </Card>
    );
  }
  else {
    const remainingViews = revealedMeta && revealedMeta.maxViews > 0
      ? Math.max(0, revealedMeta.maxViews - revealedMeta.viewCount)
      : null;

    content = (
      <Card className="share-view-panel is-decrypted">
        <div className="share-decrypted-hero">
          <AccountMark
            value={{
              presetKey: payload.presetKey,
              platform: payload.platform,
              category: payload.category,
            }}
            size="lg"
          />
          <div className="share-decrypted-hero-meta">
            <div className="account-title-line">
              <h1>{title}</h1>
              <span className={`account-region-pill ${payload.ecosystem === 'domestic' ? 'is-domestic' : ''}`}>
                {payload.region}
              </span>
            </div>
            <div className="share-live-badges">
              {remainingMs !== null && (
                <span className={`account-meta-pill ${remainingMs < 5 * 60_000 ? 'is-danger' : 'is-safe'}`}>
                  <Clock size={11.5} />
                  <span>{t('剩余有效时间 {time}', { time: formatCountdown(remainingMs) })}</span>
                </span>
              )}
              {remainingViews !== null && (
                <span className="account-meta-pill is-warn">
                  <Eye size={11.5} />
                  <span>
                    {remainingViews === 0
                      ? t('最后一次查看（刷新后失效）')
                      : t('剩余 {count} 次查看', { count: remainingViews })}
                  </span>
                </span>
              )}
            </div>
          </div>
        </div>

        {payload.shareNote && (
          <Alert
            type="info"
            showIcon
            className="mb-4"
            title={t('分享者备注')}
            description={payload.shareNote}
          />
        )}

        <div className="vault-detail-stack">
          <div className="vault-password-row">
            <div className="vault-password-meta">
              <span>{t('登录账号 / 标识')}</span>
              <code>{payload.identifier}</code>
            </div>
            <Button
              size="small"
              type="primary"
              icon={copiedKey === 'identifier' ? <Check size={13} /> : <Copy size={13} />}
              onClick={() => { void copyField('identifier', payload.identifier, t('已复制登录标识')); }}
            >
              {t(copiedKey === 'identifier' ? '已复制' : '复制')}
            </Button>
          </div>

          {payload.uid && (
            <div className="vault-password-row">
              <div className="vault-password-meta">
                <span>UID</span>
                <code>{payload.uid}</code>
              </div>
              <Button
                size="small"
                icon={copiedKey === 'uid' ? <Check size={13} /> : <Copy size={13} />}
                onClick={() => { void copyField('uid', payload.uid ?? '', t('已复制 UID')); }}
              >
                {t(copiedKey === 'uid' ? '已复制' : '复制')}
              </Button>
            </div>
          )}

          {payload.password && (
            <div className="vault-password-row">
              <div className="vault-password-meta">
                <span>{t('账号密码')}</span>
                <code>{revealPassword ? payload.password : '••••••••••••'}</code>
              </div>
              <div className="flex items-center gap-1 shrink-0">
                <Button
                  size="small"
                  type="text"
                  aria-label={t(revealPassword ? '隐藏密码' : '显示密码')}
                  icon={revealPassword ? <EyeOff size={14} /> : <Eye size={14} />}
                  onClick={() => setRevealPassword(prev => !prev)}
                />
                <Button
                  size="small"
                  type="primary"
                  icon={copiedKey === 'password' ? <Check size={13} /> : <Copy size={13} />}
                  onClick={() => { void copyField('password', payload.password ?? '', t('已复制账号密码')); }}
                >
                  {t(copiedKey === 'password' ? '已复制' : '复制密码')}
                </Button>
              </div>
            </div>
          )}

          {payload.totp && (
            <TotpLiveBadge
              totp={payload.totp}
              hasTotp
              accountName={title}
              variant="detail"
            />
          )}

          {payload.recoveryCodes && payload.recoveryCodes.length > 0 && (
            <div className="vault-recovery-list-box">
              <div className="vault-recovery-list-head">
                <span>
                  {t('一次性恢复码 ({count})', { count: payload.recoveryCodes.length })}
                </span>
                <Button
                  size="small"
                  type="link"
                  className="px-0 h-auto"
                  onClick={() => {
                    void copyField(
                      'recovery',
                      payload.recoveryCodes!.map(c => c.code).join('\n'),
                      t('已复制恢复码'),
                    );
                  }}
                >
                  {t('复制全部恢复码')}
                </Button>
              </div>
              <div className="vault-recovery-codes-grid">
                {payload.recoveryCodes.map((entry, idx) => (
                  <code
                    key={`${entry.code}-${String(idx)}`}
                    className={entry.used ? 'line-through opacity-50' : ''}
                  >
                    {entry.code}
                  </code>
                ))}
              </div>
            </div>
          )}

          {(payload.phoneHint || payload.recoveryEmail || payload.notes) && (
            <div className="share-extra-box">
              {payload.phoneHint && (
                <div className="share-extra-row">
                  <span>{t('绑定手机提示')}</span>
                  <strong>{payload.phoneHint}</strong>
                </div>
              )}
              {payload.recoveryEmail && (
                <div className="share-extra-row">
                  <span>{t('救援 / 注册邮箱')}</span>
                  <code>{payload.recoveryEmail}</code>
                </div>
              )}
              {payload.notes && (
                <div className="share-extra-row is-notes">
                  <span>{t('风控与常规备注')}</span>
                  <p>{payload.notes}</p>
                </div>
              )}
            </div>
          )}

          {payload.securityUrl && (
            <Button
              block
              icon={<ArrowUpRight size={14} />}
              href={payload.securityUrl}
              target="_blank"
              rel="noopener noreferrer"
            >
              {t('打开安全 / 登录页面')}
            </Button>
          )}
        </div>
      </Card>
    );
  }

  return (
    <main className="auth-layout share-view-layout">
      <div className="auth-tools">
        <ColorModeButton />
        <LanguageSwitcher />
      </div>
      <div className="auth-brand">
        <span className="brand-mark"><BrandLogo size={30} /></span>
        <span>
          IRM
          <span className="brand-divider">/</span>
          {' '}
          {t('临时安全分享')}
        </span>
      </div>
      {content}
      <div className="auth-footer">
        <ShieldCheck size={14} />
        <span>{t('端到端加密 · 解密仅在当前浏览器本地完成')}</span>
      </div>
    </main>
  );
}
