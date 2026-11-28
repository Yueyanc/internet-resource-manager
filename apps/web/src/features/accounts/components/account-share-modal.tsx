import {
  type Account,
  type AccountShare,
  accountSharesOptions,
  createAccountShare,
  deleteAccountShare,
  revokeAccountShare,
} from '@irm/api-client';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Alert, App, Button, Checkbox, Input, InputNumber, Modal, Segmented, Select, Tooltip } from 'antd';
import dayjs from 'dayjs';
import {
  Ban,
  Check,
  Clock,
  Copy,
  Eye,
  KeyRound,
  Link2,
  LockKeyhole,
  RefreshCw,
  Share2,
  ShieldCheck,
  Trash2,
} from 'lucide-react';
import { useMemo, useState } from 'react';

import { usePreferences } from '../../../app/preferences-context';
import { errorMessage } from '../../../shared/errors';
import { accountDisplayTitle } from '../utils/account-metrics';
import { encryptSharePayload, type SharedAccountPayload } from '../vault/share-crypto';
import { useVault } from '../vault/vault-context';
import { AccountMark } from './account-mark';

type TtlPreset = '15m' | '1h' | '24h' | '7d' | '30d' | 'custom';

const TTL_PRESET_SECONDS: Record<Exclude<TtlPreset, 'custom'>, number> = {
  '15m': 15 * 60,
  '1h': 60 * 60,
  '24h': 24 * 60 * 60,
  '7d': 7 * 24 * 60 * 60,
  '30d': 30 * 24 * 60 * 60,
};

function generatePinCode(): string {
  const buf = new Uint32Array(1);
  crypto.getRandomValues(buf);
  return String((buf[0] ?? 0) % 1_000_000).padStart(6, '0');
}

interface CreatedLinkResult {
  url: string;
  passcode: string;
  expiresAt: string;
  maxViews: number;
  hasPassword: boolean;
  hasTotp: boolean;
  hasRecoveryCodes: boolean;
}

export function AccountShareModal({
  open,
  account,
  onClose,
}: {
  open: boolean;
  account: Account;
  onClose: () => void;
}) {
  const { t, locale } = usePreferences();
  const { modal, message } = App.useApp();
  const client = useQueryClient();
  const vault = useVault();

  const summary = vault.summariesById.get(account.id);
  const secret = vault.secretsById.get(account.id);

  const hasStoredPassword = Boolean(summary?.hasPassword || secret?.password);
  const hasStoredTotp = Boolean(summary?.hasTotp || secret?.totp?.secret);
  const hasStoredRecovery = Boolean(summary?.hasRecoveryCodes || (secret?.recoveryCodes.length ?? 0) > 0);
  const hasAnyStoredSecret = hasStoredPassword || hasStoredTotp || hasStoredRecovery;
  const secretsLocked = hasAnyStoredSecret && !vault.unlocked;

  const [ttlPreset, setTtlPreset] = useState<TtlPreset>('24h');
  const [customHours, setCustomHours] = useState<number>(48);
  const [maxViews, setMaxViews] = useState<number>(0);
  const [includePassword, setIncludePassword] = useState<boolean>(true);
  const [includeTotp, setIncludeTotp] = useState<boolean>(true);
  const [includeRecoveryCodes, setIncludeRecoveryCodes] = useState<boolean>(false);
  const [includeExtraNotes, setIncludeExtraNotes] = useState<boolean>(false);
  const [passcode, setPasscode] = useState<string>('');
  const [label, setLabel] = useState<string>('');
  const [createdResult, setCreatedResult] = useState<CreatedLinkResult | null>(null);
  const [copiedTarget, setCopiedTarget] = useState<'url' | 'bundle' | null>(null);

  const sharesQuery = useQuery({
    ...accountSharesOptions(account.id),
    enabled: open,
  });

  const title = accountDisplayTitle(account);
  const effectiveHasPassword = Boolean(includePassword && vault.unlocked && secret?.password);
  const effectiveHasTotp = Boolean(includeTotp && vault.unlocked && secret?.totp?.secret);
  const effectiveHasRecovery = Boolean(includeRecoveryCodes && vault.unlocked && (secret?.recoveryCodes.length ?? 0) > 0);

  const expiresInSeconds = useMemo(() => {
    if (ttlPreset !== 'custom') return TTL_PRESET_SECONDS[ttlPreset];
    const clampedHours = Math.min(90 * 24, Math.max(1, Math.round(customHours || 1)));
    return clampedHours * 3600;
  }, [ttlPreset, customHours]);

  const isLoopbackOrigin = useMemo(() => {
    if (typeof window === 'undefined') return false;
    const host = window.location.hostname;
    return host === 'localhost' || host === '127.0.0.1' || host === '::1';
  }, []);

  const createMutation = useMutation({
    mutationFn: async () => {
      if (typeof window === 'undefined' || !window.crypto?.subtle) {
        throw new Error(t('当前浏览器环境不支持端到端加密（需要 HTTPS 或 localhost）'));
      }
      const cleanPasscode = passcode.trim();
      if (cleanPasscode && (cleanPasscode.length < 4 || cleanPasscode.length > 64)) {
        throw new Error(t('访问提取码长度须为 4–64 位'));
      }

      const payload: SharedAccountPayload = {
        v: 1,
        presetKey: account.presetKey,
        platform: account.platform,
        label: account.label,
        category: account.category,
        ecosystem: account.ecosystem,
        region: account.region,
        identifier: account.identifier,
        uid: account.uid || undefined,
        securityUrl: account.securityUrl || undefined,
        shareNote: label.trim() || undefined,
        ...(includeExtraNotes
          ? {
              phoneHint: account.phoneHint || undefined,
              recoveryEmail: account.recoveryEmail || undefined,
              notes: account.notes || undefined,
            }
          : {}),
        ...(effectiveHasPassword && secret?.password ? { password: secret.password } : {}),
        ...(effectiveHasTotp && secret?.totp ? { totp: secret.totp } : {}),
        ...(effectiveHasRecovery && secret?.recoveryCodes.length ? { recoveryCodes: secret.recoveryCodes } : {}),
      };

      const { ciphertext, keyFragment } = await encryptSharePayload(payload);
      const res = await createAccountShare(account.id, {
        label: label.trim(),
        ciphertext,
        expiresInSeconds,
        maxViews,
        passcode: cleanPasscode,
        hasPassword: effectiveHasPassword,
        hasTotp: effectiveHasTotp,
        hasRecoveryCodes: effectiveHasRecovery,
      });

      return {
        url: `${window.location.origin}/share/${res.shareToken}#${keyFragment}`,
        passcode: cleanPasscode,
        expiresAt: res.share.expiresAt,
        maxViews: res.share.maxViews,
        hasPassword: res.share.hasPassword,
        hasTotp: res.share.hasTotp,
        hasRecoveryCodes: res.share.hasRecoveryCodes,
      };
    },
    onSuccess: async (result) => {
      setCreatedResult(result);
      setPasscode('');
      setLabel('');
      await client.invalidateQueries({ queryKey: ['account-shares', account.id] });
      void message.success(t('已生成端到端加密分享链接'));
    },
    onError: (err) => {
      void message.error(errorMessage(err, locale));
    },
  });

  const revokeMutation = useMutation({
    mutationFn: (shareId: string) => revokeAccountShare(shareId),
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: ['account-shares', account.id] });
      void message.success(t('已立即撤销该分享链接'));
    },
    onError: (err) => {
      void message.error(errorMessage(err, locale));
    },
  });

  const deleteMutation = useMutation({
    mutationFn: (shareId: string) => deleteAccountShare(shareId),
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: ['account-shares', account.id] });
      void message.success(t('已删除分享记录'));
    },
    onError: (err) => {
      void message.error(errorMessage(err, locale));
    },
  });

  const copyText = async (target: 'url' | 'bundle', text: string, toast: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setCopiedTarget(target);
      window.setTimeout(() => setCopiedTarget(prev => (prev === target ? null : prev)), 1800);
      void message.success(toast);
    }
    catch {
      /* Ignore clipboard denial. */
    }
  };

  const buildShareText = (res: CreatedLinkResult) => {
    const lines = [
      `${t('账号临时分享')} · ${title}`,
      `${t('访问链接')}：${res.url}`,
      ...(res.passcode ? [`${t('访问提取码')}：${res.passcode}`] : []),
      `${t('有效期至')}：${dayjs(res.expiresAt).format('YYYY-MM-DD HH:mm')}`,
      ...(res.maxViews > 0 ? [`${t('查看次数限制')}：${t('最多 {count} 次', { count: res.maxViews })}`] : []),
    ];
    return lines.join('\n');
  };

  const statusMeta = (share: AccountShare) => {
    switch (share.status) {
      case 'active':
        return { label: t('生效中'), cls: 'is-safe' };
      case 'expired':
        return { label: t('已过期'), cls: '' };
      case 'revoked':
        return { label: t('已撤销'), cls: 'is-danger' };
      case 'exhausted':
        return { label: t('次数已用尽'), cls: 'is-warn' };
    }
  };

  const shares = sharesQuery.data?.items ?? [];

  return (
    <Modal
      open={open}
      onCancel={onClose}
      footer={null}
      width={620}
      centered
      destroyOnHidden
      title={(
        <div className="cf-modal-title">
          <span className="cf-brand-badge" aria-hidden="true">
            <Share2 size={17} />
          </span>
          <div>
            <h3>{t('临时分享账号凭据')}</h3>
            <p>{t('端到端加密生成限时链接，对方可在有效期内查看密码与实时 2FA 动态码，随时可撤销。')}</p>
          </div>
        </div>
      )}
    >
      <div className="share-modal-body">
        <div className="share-account-banner">
          <AccountMark value={account} size="md" />
          <div className="share-account-banner-meta">
            <strong>{title}</strong>
            <code>{account.identifier}</code>
          </div>
          <span className={`account-region-pill ${account.ecosystem === 'domestic' ? 'is-domestic' : ''}`}>
            {account.region}
          </span>
        </div>

        {secretsLocked && (
          <Alert
            type="warning"
            showIcon
            title={t('加密保险箱当前已锁定，解锁后方可打包分享账号密码或 2FA 动态码')}
            action={(
              <Button
                size="small"
                type="primary"
                icon={<LockKeyhole size={13} />}
                onClick={() => vault.openModal('unlock')}
              >
                {t('立即解锁')}
              </Button>
            )}
          />
        )}

        {createdResult && (
          <div className="share-result-card">
            <div className="share-result-head">
              <span className="inline-flex items-center gap-1.5 font-semibold">
                <ShieldCheck size={15} />
                {t('端到端加密链接已就绪')}
              </span>
              <span className="share-result-expiry">
                <Clock size={12} />
                {t('有效期至 {time}', { time: dayjs(createdResult.expiresAt).format('MM-DD HH:mm') })}
              </span>
            </div>

            <div className="share-link-box">
              <code className="share-link-text">{createdResult.url}</code>
            </div>

            {createdResult.passcode && (
              <div className="share-passcode-line">
                <span>{t('访问提取码')}</span>
                <code>{createdResult.passcode}</code>
              </div>
            )}

            <div className="share-result-actions">
              <Button
                type="primary"
                icon={copiedTarget === 'url' ? <Check size={14} /> : <Copy size={14} />}
                onClick={() => { void copyText('url', createdResult.url, t('已复制分享链接')); }}
              >
                {t(copiedTarget === 'url' ? '已复制链接' : '复制链接')}
              </Button>
              <Button
                icon={copiedTarget === 'bundle' ? <Check size={14} /> : <Link2 size={14} />}
                onClick={() => { void copyText('bundle', buildShareText(createdResult), t('已复制完整分享文案')); }}
              >
                {t('复制分享文案')}
              </Button>
            </div>

            <p className="share-result-note">
              {t('解密密钥仅位于链接 # 号之后，服务端不会保存明文或解密密钥；关闭此窗口后将无法再次查看完整链接。')}
            </p>

            {isLoopbackOrigin && (
              <p className="share-result-note is-warn">
                {t('提示：当前通过本机地址生成链接；如需外网远程分享，请使用已配置的公网域名访问后再创建，或将链接前缀替换为你的公网域名。')}
              </p>
            )}
          </div>
        )}

        <div className="share-form-box">
          <div className="share-field-block">
            <label>{t('分享有效期')}</label>
            <div className="share-ttl-row">
              <Segmented
                value={ttlPreset}
                onChange={val => setTtlPreset(val as TtlPreset)}
                options={[
                  { value: '15m', label: t('15 分钟') },
                  { value: '1h', label: t('1 小时') },
                  { value: '24h', label: t('24 小时') },
                  { value: '7d', label: t('7 天') },
                  { value: '30d', label: t('30 天') },
                  { value: 'custom', label: t('自定义') },
                ]}
              />
              {ttlPreset === 'custom' && (
                <InputNumber
                  min={1}
                  max={90 * 24}
                  value={customHours}
                  onChange={v => setCustomHours(Number(v ?? 24))}
                  suffix={t('小时')}
                  style={{ width: 112 }}
                />
              )}
            </div>
          </div>

          <div className="share-field-block">
            <label>{t('选择要分享的内容')}</label>
            <div className="share-checkbox-grid">
              <Checkbox checked disabled>
                <span>{t('登录标识与平台信息')}</span>
              </Checkbox>
              <Checkbox
                checked={includePassword && hasStoredPassword && !secretsLocked}
                disabled={!hasStoredPassword || secretsLocked}
                onChange={e => setIncludePassword(e.target.checked)}
              >
                <span>
                  {t('账号密码')}
                  {!hasStoredPassword && <em className="share-dim-hint">{` (${t('未录入')})`}</em>}
                </span>
              </Checkbox>
              <Checkbox
                checked={includeTotp && hasStoredTotp && !secretsLocked}
                disabled={!hasStoredTotp || secretsLocked}
                onChange={e => setIncludeTotp(e.target.checked)}
              >
                <span>
                  {t('2FA 动态验证码 (TOTP)')}
                  {!hasStoredTotp && <em className="share-dim-hint">{` (${t('未录入')})`}</em>}
                </span>
              </Checkbox>
              <Checkbox
                checked={includeRecoveryCodes && hasStoredRecovery && !secretsLocked}
                disabled={!hasStoredRecovery || secretsLocked}
                onChange={e => setIncludeRecoveryCodes(e.target.checked)}
              >
                <span>
                  {t('一次性恢复码')}
                  {!hasStoredRecovery && <em className="share-dim-hint">{` (${t('未录入')})`}</em>}
                </span>
              </Checkbox>
              <Checkbox
                checked={includeExtraNotes}
                disabled={!account.phoneHint && !account.recoveryEmail && !account.notes}
                onChange={e => setIncludeExtraNotes(e.target.checked)}
              >
                <span>{t('备注、绑定手机与救援邮箱')}</span>
              </Checkbox>
            </div>
          </div>

          <div className="share-two-col">
            <div className="share-field-block">
              <label>{t('查看次数限制')}</label>
              <Select
                value={maxViews}
                onChange={setMaxViews}
                className="w-full"
                options={[
                  { value: 0, label: t('有效期内不限次数') },
                  { value: 1, label: t('1 次（阅后即焚）') },
                  { value: 3, label: t('最多 3 次') },
                  { value: 5, label: t('最多 5 次') },
                  { value: 10, label: t('最多 10 次') },
                ]}
              />
            </div>

            <div className="share-field-block">
              <label>{t('访问提取码（选填）')}</label>
              <div className="flex items-center gap-1.5">
                <Input
                  value={passcode}
                  onChange={e => setPasscode(e.target.value)}
                  maxLength={64}
                  placeholder={t('4–64 位，留空免提取码')}
                  autoComplete="off"
                />
                <Tooltip title={t('随机生成 6 位数字提取码')}>
                  <Button
                    aria-label={t('随机生成 6 位数字提取码')}
                    icon={<RefreshCw size={13.5} />}
                    onClick={() => setPasscode(generatePinCode())}
                  />
                </Tooltip>
              </div>
            </div>
          </div>

          <div className="share-field-block">
            <label>{t('分享说明 / 接收人备注（选填）')}</label>
            <Input
              value={label}
              onChange={e => setLabel(e.target.value)}
              maxLength={80}
              placeholder={t('例如：给研发同事临时登录发版，请勿修改密码')}
            />
          </div>

          <div className="share-form-footer">
            <Button onClick={onClose}>{t('关闭')}</Button>
            <Button
              type="primary"
              icon={<Share2 size={14} />}
              loading={createMutation.isPending}
              onClick={() => createMutation.mutate()}
            >
              {t('生成加密分享链接')}
            </Button>
          </div>
        </div>

        {shares.length > 0 && (
          <div className="share-history-section">
            <div className="share-history-head">
              <span>{t('该账号的分享记录 ({count})', { count: shares.length })}</span>
            </div>
            <div className="share-history-list">
              {shares.map((share) => {
                const st = statusMeta(share);
                const isActive = share.status === 'active';
                return (
                  <div key={share.id} className="share-history-item">
                    <div className="share-history-main">
                      <div className="share-history-top">
                        <strong>{share.label || t('临时分享链接')}</strong>
                        <span className={`account-meta-pill ${st.cls}`}>{st.label}</span>
                        {share.requiresPasscode && (
                          <span className="account-mini-tag">
                            <KeyRound size={11} className="inline mr-1" />
                            {t('需提取码')}
                          </span>
                        )}
                        {share.hasPassword && <span className="account-mini-tag">{t('密码')}</span>}
                        {share.hasTotp && <span className="account-mini-tag">2FA</span>}
                        {share.hasRecoveryCodes && <span className="account-mini-tag">{t('恢复码')}</span>}
                      </div>
                      <div className="share-history-meta">
                        <span>
                          <Clock size={11.5} className="inline mr-1" />
                          {t('到期：{time}', { time: dayjs(share.expiresAt).format('YYYY-MM-DD HH:mm') })}
                        </span>
                        <span>
                          <Eye size={11.5} className="inline mr-1" />
                          {share.maxViews > 0
                            ? t('已查看 {used}/{max} 次', { used: share.viewCount, max: share.maxViews })
                            : t('已查看 {used} 次', { used: share.viewCount })}
                        </span>
                        {share.lastAccessedAt && (
                          <span>
                            {t('最近访问：{time}', { time: dayjs(share.lastAccessedAt).format('MM-DD HH:mm') })}
                          </span>
                        )}
                      </div>
                    </div>

                    <div className="share-history-actions">
                      {isActive && (
                        <Button
                          size="small"
                          danger
                          icon={<Ban size={12.5} />}
                          loading={revokeMutation.isPending && revokeMutation.variables === share.id}
                          onClick={() => {
                            modal.confirm({
                              title: t('确认立即撤销该分享链接？'),
                              content: t('撤销后持有链接的人将无法再次打开查看。'),
                              okText: t('立即撤销'),
                              cancelText: t('取消'),
                              okButtonProps: { danger: true },
                              onOk: () => revokeMutation.mutateAsync(share.id),
                            });
                          }}
                        >
                          {t('撤销')}
                        </Button>
                      )}
                      <Button
                        size="small"
                        type="text"
                        danger
                        aria-label={t('删除分享记录')}
                        icon={<Trash2 size={13.5} />}
                        loading={deleteMutation.isPending && deleteMutation.variables === share.id}
                        onClick={() => deleteMutation.mutate(share.id)}
                      />
                    </div>
                  </div>
                );
              })}
            </div>
          </div>
        )}
      </div>
    </Modal>
  );
}
