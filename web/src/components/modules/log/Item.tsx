'use client';

import { lazy, memo, Suspense, type RefObject, useEffect, useId, useMemo, useState } from 'react';
import {
    Clock,
    Zap,
    Brain,
    Gauge,
    AlertCircle,
    ArrowDownToLine,
    ArrowUpFromLine,
    DollarSign,
    ArrowRight,
    ArrowDown,
    Send,
    MessageSquare,
    Loader2,
    RotateCw,
    ChevronDown,
    Pin,
    KeyRound,
    CircleOff,
    Link,
} from 'lucide-react';
import { useLocale, useTranslations } from 'next-intl';
import { motion, AnimatePresence } from 'motion/react';
import { useTheme } from 'next-themes';
import {
    getLogDetail,
    useCancelLogRequest,
    type RelayLog,
    type RelayLogWSMode,
    type RelayLogWSExecMode,
    type RelayLogWSRecovery,
    type ChannelAttempt,
    type AttemptStatus,
    type LogSiteActionTarget as ApiLogSiteActionTarget,
    type LogSiteActionTargets as ApiLogSiteActionTargets,
} from '@/api/endpoints/log';
import { getModelIcon } from '@/lib/model-icons';
import { SPRING } from '@/lib/animations/fluid-transitions';
import { Badge } from '@/components/ui/badge';
import { cn } from '@/lib/utils';
import { CopyIconButton } from '@/components/common/CopyButton';
import {
    MorphingDialog,
    MorphingDialogContainer,
    MorphingDialogContent,
    MorphingDialogClose,
    MorphingDialogTitle,
    MorphingDialogDescription,
} from '@/components/ui/morphing-dialog';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/animate-ui/components/animate/tooltip';
import { toast } from '@/components/common/Toast';

const LazyJsonViewer = lazy(() => import('./JsonViewer'));

export type LogSiteActionTarget = ApiLogSiteActionTarget;
export type LogSiteActionTargets = ApiLogSiteActionTargets;

function formatTime(timestamp: number, locale: string): string {
    const date = new Date(timestamp * 1000);
    return date.toLocaleString(locale || 'zh-Hans', {
        month: '2-digit',
        day: '2-digit',
        hour: '2-digit',
        minute: '2-digit',
        second: '2-digit',
    });
}

function formatDuration(ms: number): string {
    if (ms < 1000) return `${ms}ms`;
    return `${(ms / 1000).toFixed(2)}s`;
}

function formatDurationCompact(ms: number): string {
    if (ms < 1000) return `${ms}ms`;
    const s = ms / 1000;
    if (s < 10) return `${s.toFixed(2)}s`;
    if (s < 100) return `${s.toFixed(1)}s`;
    return `${Math.round(s)}s`;
}

function formatTPS(value: number | null | undefined): string {
    return value != null && Number.isFinite(value) ? value.toFixed(2) : '—';
}

function getSafeBrandBadgeStyle(brandColor: string): React.CSSProperties | undefined {
    const normalized = brandColor.trim().toLowerCase();
    // 纯黑/纯白品牌色在深色/浅色模式下对比度极差，退回语义 secondary 配色
    if (normalized === '#000000' || normalized === '#000' || normalized === '#ffffff' || normalized === '#fff') {
        return undefined;
    }
    return {
        backgroundColor: `${brandColor}18`,
        color: brandColor,
    };
}

function sanitizeErrorMessage(raw: string | undefined | null): string {
    if (!raw) return '';
    let text = raw.replace(/^upstream error:\s*(\d+):\s*/i, (_m, code) => `[HTTP ${code}] `);
    if (/<\/?(html|body|head|title|div|p|h[1-6]|br|script|style)[\s>]/i.test(text)) {
        const titleMatch = text.match(/<title[^>]*>([\s\S]*?)<\/title>/i);
        const h1Match = text.match(/<h1[^>]*>([\s\S]*?)<\/h1>/i);
        const summarySource = titleMatch?.[1] || h1Match?.[1] || '';
        const summary = summarySource
            ? summarySource.replace(/<[^>]+>/g, ' ').replace(/\s+/g, ' ').trim()
            : '(HTML response)';
        const stripped = text
            .replace(/<script[\s\S]*?<\/script>/gi, ' ')
            .replace(/<style[\s\S]*?<\/style>/gi, ' ')
            .replace(/<[^>]+>/g, ' ')
            .replace(/&nbsp;/gi, ' ')
            .replace(/&amp;/gi, '&')
            .replace(/&lt;/gi, '<')
            .replace(/&gt;/gi, '>')
            .replace(/&quot;/gi, '"')
            .replace(/\s+/g, ' ')
            .trim();
        const detail = stripped.length > 500 ? `${stripped.slice(0, 500)}…` : stripped;
        text = summary && detail && detail !== summary ? `${summary} — ${detail}` : (summary || detail || '(HTML response)');
    }
    return text;
}

interface MergedAttempt extends ChannelAttempt {
    repeat: number;
    lastAttemptNum: number;
    totalDuration: number;
}

function mergeAdjacentAttempts(attempts: ChannelAttempt[]): MergedAttempt[] {
    const out: MergedAttempt[] = [];
    for (const a of attempts) {
        const last = out[out.length - 1];
        if (
            last
            && last.channel_id === a.channel_id
            && last.channel_key_id === a.channel_key_id
            && last.key_remark === a.key_remark
            && last.model_name === a.model_name
            && last.status === a.status
            && (last.msg ?? '') === (a.msg ?? '')
        ) {
            last.repeat += 1;
            last.lastAttemptNum = a.attempt_num;
            last.totalDuration += a.duration;
            continue;
        }
        out.push({
            ...a,
            repeat: 1,
            lastAttemptNum: a.attempt_num,
            totalDuration: a.duration,
        });
    }
    return out;
}

function getAttemptKeyLabel(attempt: ChannelAttempt) {
    if (attempt.status !== 'success' && attempt.status !== 'failed') return '';
    return attempt.key_remark?.trim() || (attempt.channel_key_id ? `#${attempt.channel_key_id}` : '');
}

export function makeDisableTargetKey(target: LogSiteActionTarget | null | undefined) {
    if (!target) return '';
    return `${target.site_id}\u0000${target.account_id}\u0000${target.group_key}\u0000${target.model_name}`;
}

function formatCompactTokenCount(value: number): string {
    if (value < 1000) return value.toLocaleString();
    // 截断到指定小数位（非四舍五入）：先放大取 floor 再缩回，1e-9 修正浮点下溢。
    const trunc = (n: number, decimals: number) => {
        const factor = 10 ** decimals;
        return (Math.floor(n * factor + 1e-9) / factor).toFixed(decimals);
    };
    if (value < 10000) return `${trunc(value / 1000, 2)}K`;
    if (value < 1000000) return `${trunc(value / 1000, 1)}K`;
    return `${trunc(value / 1000000, 2)}M`;
}

function hasCacheTokens(log: RelayLog) {
    return (log.cache_read_tokens != null && log.cache_read_tokens > 0)
        || (log.cache_write_tokens != null && log.cache_write_tokens > 0);
}

function getHeadlineInputTokens(log: RelayLog) {
    return log.bill_input_tokens ?? log.input_tokens;
}

function getCacheHitRate(log: RelayLog) {
    const read = log.cache_read_tokens ?? 0;
    const write = log.cache_write_tokens ?? 0;
    const input = log.bill_input_tokens == null ? log.input_tokens : log.bill_input_tokens + read + write;
    return input > 0 && log.cache_read_tokens != null ? `${(100 * read / input).toFixed(2)}%` : '—';
}

function getWSBadgeMeta(mode: RelayLogWSMode | null | undefined, usedWS: boolean | undefined, t: ReturnType<typeof useTranslations<'log.card'>>) {
    if (!usedWS && !mode) return null;

    switch (mode) {
        case 'continuation':
            return {
                label: t('wsContinuation'),
                className: 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-400',
                description: t('wsContinuationHint'),
            };
        case 'replay':
            return {
                label: t('wsReplay'),
                className: 'bg-amber-500/10 text-amber-700 dark:text-amber-300',
                description: t('wsReplayHint'),
            };
        case 'fresh':
        default:
            return {
                label: t('ws'),
                className: 'bg-cyan-500/10 text-cyan-600 dark:text-cyan-400',
                description: t('wsFreshHint'),
            };
    }
}

function getWSExecBadgeMeta(mode: RelayLogWSExecMode | null | undefined, t: ReturnType<typeof useTranslations<'log.card'>>) {
    switch (mode) {
        case 'passthrough':
            return {
                label: t('wsPassthrough'),
                className: 'bg-violet-500/10 text-violet-700 dark:text-violet-300',
                description: t('wsPassthroughHint'),
            };
        case 'transform':
            return {
                label: t('wsTransform'),
                className: 'bg-indigo-500/10 text-indigo-700 dark:text-indigo-300',
                description: t('wsTransformHint'),
            };
        default:
            return null;
    }
}

function getWSRecoveryBadgeMeta(recovery: RelayLogWSRecovery | null | undefined, t: ReturnType<typeof useTranslations<'log.card'>>) {
    switch (recovery) {
        case 'reconnect':
            return {
                label: t('wsReconnect'),
                className: 'bg-sky-500/10 text-sky-700 dark:text-sky-300',
                description: t('wsReconnectHint'),
            };
        case 'replay':
            return {
                label: t('wsReplayRecovery'),
                className: 'bg-amber-500/10 text-amber-700 dark:text-amber-300',
                description: t('wsReplayRecoveryHint'),
            };
        case 'downgrade':
            return {
                label: t('wsDowngrade'),
                className: 'bg-slate-500/10 text-slate-700 dark:text-slate-300',
                description: t('wsDowngradeHint'),
            };
        default:
            return null;
    }
}

function getAttemptStatusMeta(status: AttemptStatus, t: ReturnType<typeof useTranslations<'log.card'>>) {
    switch (status) {
        case 'running':
            return {
                label: t('running'),
                badgeClassName: 'bg-sky-500/15 text-sky-700 dark:text-sky-300',
                containerClassName: 'bg-sky-500/5 border-sky-500/20',
                messageClassName: 'text-muted-foreground border-border',
            };
        case 'success':
            return {
                label: t('success'),
                badgeClassName: 'bg-primary/15 text-primary',
                containerClassName: 'bg-primary/5 border-primary/20 hover:bg-primary/10',
                messageClassName: 'text-primary/90 border-primary/30',
            };
        case 'skipped':
            return {
                label: t('skipped'),
                badgeClassName: 'bg-muted text-muted-foreground',
                containerClassName: 'bg-muted/40 border-border/60 hover:bg-muted/60',
                messageClassName: 'text-muted-foreground border-border/50',
            };
        case 'circuit_break':
            return {
                label: t('circuitBreak'),
                badgeClassName: 'bg-amber-500/15 text-amber-700 dark:text-amber-300',
                containerClassName: 'bg-amber-500/5 border-amber-500/20 hover:bg-amber-500/10',
                messageClassName: 'text-amber-700 dark:text-amber-300 border-amber-500/30',
            };
        case 'failed':
        default:
            return {
                label: t('failed'),
                badgeClassName: 'bg-destructive/15 text-destructive',
                containerClassName: 'bg-destructive/5 border-destructive/20 hover:bg-destructive/10',
                messageClassName: 'text-destructive/90 border-destructive/30',
            };
    }
}

interface RetryBadgeWithTooltipProps {
    channelName: string;
    brandColor: string;
    attempts: ChannelAttempt[];
}

function RetryBadgeWithTooltip({ channelName, brandColor, attempts }: RetryBadgeWithTooltipProps) {
    const t = useTranslations('log.card');
    const merged = useMemo(() => mergeAdjacentAttempts(attempts), [attempts]);
    const badgeStyle = getSafeBrandBadgeStyle(brandColor);

    return (
        <Tooltip>
            <TooltipTrigger asChild>
                <Badge
                    variant="secondary"
                    className="h-5 max-w-full shrink-0 gap-1 px-1.5 py-0 text-xs cursor-help"
                    style={badgeStyle}
                >
                    <RotateCw className="size-3 shrink-0 opacity-80" />
                    <span className="truncate max-w-[12rem]">{channelName}</span>
                </Badge>
            </TooltipTrigger>
            <TooltipContent className="border bg-card p-2 min-w-[260px] max-w-[90vw] shadow-sm rounded-3xl flex flex-col gap-1">
                {merged.map((attempt, idx) => {
                    const statusMeta = getAttemptStatusMeta(attempt.status, t);
                    const keyLabel = getAttemptKeyLabel(attempt);

                    return (
                        <div key={idx} className="flex flex-col w-full">
                            <div className="flex items-center gap-2 rounded-md px-2 py-1.5 hover:bg-muted/50 transition-colors">
                                <Badge
                                    className={cn(
                                        'h-5 shrink-0 px-1.5 text-[10px] font-bold uppercase shadow-none border-0',
                                        statusMeta.badgeClassName,
                                    )}
                                >
                                    {statusMeta.label}
                                </Badge>
                                <div className="flex min-w-0 flex-col flex-1">
                                    <span className="truncate text-xs font-semibold text-foreground">
                                        {attempt.channel_name}
                                    </span>
                                    <span className="truncate text-[10px] text-muted-foreground">
                                        {attempt.model_name} • {formatDuration(attempt.totalDuration)}
                                    </span>
                                    {keyLabel && (
                                        <span className="truncate text-[10px] text-muted-foreground" title={keyLabel}>
                                            {t('upstreamKey', { key: keyLabel })}
                                        </span>
                                    )}
                                </div>
                                {attempt.repeat > 1 ? (
                                    <Badge variant="outline" className="shrink-0 h-5 px-1.5 text-[10px] font-semibold tabular-nums">
                                        ×{attempt.repeat}
                                    </Badge>
                                ) : null}
                            </div>
                            {idx < merged.length - 1 ? (
                                <div className="flex justify-center py-0.5">
                                    <ArrowDown className="size-3 text-muted-foreground/30" />
                                </div>
                            ) : null}
                        </div>
                    );
                })}
            </TooltipContent>
        </Tooltip>
    );
}

function WSModeBadge({ log, interactive = true }: { log: RelayLog; interactive?: boolean }) {
    const t = useTranslations('log.card');
    const modeMeta = getWSBadgeMeta(log.ws_mode, log.used_ws, t);
    const execMeta = getWSExecBadgeMeta(log.ws_exec_mode, t);
    const recoveryMeta = getWSRecoveryBadgeMeta(log.ws_recovery, t);

    if (!modeMeta && !execMeta && !recoveryMeta) return null;

    if (!interactive) {
        return (
            <>
                {modeMeta ? (
                    <Badge
                        variant="secondary"
                        title={modeMeta.description}
                        className={cn('h-5 shrink-0 gap-1 px-1.5 py-0 text-[11px]', modeMeta.className)}
                    >
                        <Link className="size-2.5 shrink-0" />
                        {modeMeta.label}
                    </Badge>
                ) : null}
                {execMeta ? (
                    <Badge
                        variant="secondary"
                        title={execMeta.description}
                        className={cn('h-5 shrink-0 gap-1 px-1.5 py-0 text-[11px]', execMeta.className)}
                    >
                        <Link className="size-2.5 shrink-0" />
                        {execMeta.label}
                    </Badge>
                ) : null}
                {recoveryMeta ? (
                    <Badge
                        variant="secondary"
                        title={recoveryMeta.description}
                        className={cn('h-5 shrink-0 gap-1 px-1.5 py-0 text-[11px]', recoveryMeta.className)}
                    >
                        <RotateCw className="size-2.5 shrink-0" />
                        {recoveryMeta.label}
                    </Badge>
                ) : null}
            </>
        );
    }

    return (
        <div className="flex flex-wrap items-center gap-1.5">
            {modeMeta ? (
                <Tooltip>
                    <TooltipTrigger asChild>
                        <Badge
                            variant="secondary"
                            className={cn('h-5 shrink-0 gap-1 px-1.5 py-0 text-xs', modeMeta.className)}
                        >
                            <Link className="size-3 shrink-0" />
                            {modeMeta.label}
                        </Badge>
                    </TooltipTrigger>
                    <TooltipContent>{modeMeta.description}</TooltipContent>
                </Tooltip>
            ) : null}
            {execMeta ? (
                <Tooltip>
                    <TooltipTrigger asChild>
                        <Badge
                            variant="secondary"
                            className={cn('h-5 shrink-0 gap-1 px-1.5 py-0 text-xs', execMeta.className)}
                        >
                            <Link className="size-3 shrink-0" />
                            {execMeta.label}
                        </Badge>
                    </TooltipTrigger>
                    <TooltipContent>{execMeta.description}</TooltipContent>
                </Tooltip>
            ) : null}
            {recoveryMeta ? (
                <Tooltip>
                    <TooltipTrigger asChild>
                        <Badge
                            variant="secondary"
                            className={cn('h-5 shrink-0 gap-1 px-1.5 py-0 text-xs', recoveryMeta.className)}
                        >
                            <RotateCw className="size-3 shrink-0" />
                            {recoveryMeta.label}
                        </Badge>
                    </TooltipTrigger>
                    <TooltipContent>{recoveryMeta.description}</TooltipContent>
                </Tooltip>
            ) : null}
        </div>
    );
}

function DeferredJsonContentInner({ content, fallbackText, isLoading }: { content: string | undefined; fallbackText: string; isLoading?: boolean }) {
    const tCommon = useTranslations('common');
    const { resolvedTheme } = useTheme();
    const [shouldRender, setShouldRender] = useState(false);

    const parsed = useMemo(() => {
        if (!content) return { isJson: false, data: null };
        try {
            return { isJson: true, data: JSON.parse(content) };
        } catch {
            return { isJson: false, data: content };
        }
    }, [content]);

    useEffect(() => {
        const timer = setTimeout(() => setShouldRender(true), 120);
        return () => clearTimeout(timer);
    }, []);

    if (!content) {
        return (
            <pre className="p-3 sm:p-4 text-xs text-muted-foreground whitespace-pre-wrap wrap-break-word leading-relaxed">
                {isLoading ? tCommon('loading') : fallbackText}
            </pre>
        );
    }

    return (
        <AnimatePresence mode="wait">
            {!shouldRender ? (
                <motion.div
                    key="loading"
                    initial={{ opacity: 0 }}
                    animate={{ opacity: 1 }}
                    exit={{ opacity: 0 }}
                    transition={{ duration: 0.15 }}
                    className="p-4 flex items-center justify-center h-full"
                >
                    <Loader2 className="h-5 w-5 text-muted-foreground animate-spin" />
                </motion.div>
            ) : parsed.isJson ? (
                <motion.div
                    key="json"
                    initial={{ opacity: 0 }}
                    animate={{ opacity: 1 }}
                    exit={{ opacity: 0 }}
                    transition={{ duration: 0.2 }}
                    className="p-3 sm:p-4"
                >
                    <Suspense
                        fallback={
                            <div className="flex items-center justify-center py-6">
                                <Loader2 className="h-5 w-5 text-muted-foreground animate-spin" />
                            </div>
                        }
                    >
                        <LazyJsonViewer
                            value={parsed.data as object}
                            isDark={resolvedTheme === 'dark'}
                        />
                    </Suspense>
                </motion.div>
            ) : (
                <motion.pre
                    key="text"
                    initial={{ opacity: 0 }}
                    animate={{ opacity: 1 }}
                    exit={{ opacity: 0 }}
                    transition={{ duration: 0.2 }}
                    className="p-3 sm:p-4 text-xs text-muted-foreground whitespace-pre-wrap wrap-break-word font-mono leading-relaxed"
                >
                    {content}
                </motion.pre>
            )}
        </AnimatePresence>
    );
}

function DeferredJsonContent({ content, fallbackText, isLoading }: { content: string | undefined; fallbackText: string; isLoading?: boolean }) {
    return <DeferredJsonContentInner content={content} fallbackText={fallbackText} isLoading={isLoading} />;
}

function AttemptDisableButton({
    target,
    pending,
    onDisable,
}: {
    target: LogSiteActionTarget | null;
    pending: boolean;
    onDisable: (target: LogSiteActionTarget) => void;
}) {
    const t = useTranslations('log.card');

    if (!target?.can_disable_model) return null;

    const tooltipLabel = target.model_disabled
        ? t('disabled')
        : pending
            ? t('disabling')
            : t('disableModel');

    return (
        <Tooltip>
            <TooltipTrigger asChild>
                <button
                    type="button"
                    disabled={pending || target.model_disabled}
                    onClick={() => onDisable(target)}
                    className={cn(
                        'inline-flex size-7 items-center justify-center rounded-lg transition disabled:cursor-not-allowed disabled:opacity-60',
                        target.model_disabled
                            ? 'text-destructive hover:bg-destructive/10'
                            : 'text-muted-foreground hover:bg-destructive/10 hover:text-destructive',
                    )}
                >
                    {pending ? (
                        <Loader2 className="size-4 animate-spin" />
                    ) : (
                        <CircleOff className="size-4" />
                    )}
                </button>
            </TooltipTrigger>
            <TooltipContent>{tooltipLabel}</TooltipContent>
        </Tooltip>
    );
}

export const ActiveLogCard = memo(function ActiveLogCard({ log }: { log: RelayLog }) {
    const t = useTranslations('log.card');
    const cancelRequest = useCancelLogRequest();
    const retrying = log.attempts?.some((attempt) => attempt.status === 'failed');
    const generatedMS = log.use_time - log.ftut;
    const charsPerSecond = log.ftut > 0 && generatedMS > 0 && log.live_chars
        ? (log.live_chars * 1000 / generatedMS).toFixed(1)
        : null;

    return (
        <article className="relative flex flex-wrap items-center justify-between gap-3 overflow-hidden rounded-2xl border border-sky-500/30 bg-card px-3.5 py-3 shadow-xs sm:rounded-3xl sm:px-4">
            <div className="octo-live-shimmer pointer-events-none absolute inset-x-0 top-0 h-[2px] bg-sky-500/15" aria-hidden="true" />
            <div className="min-w-0 flex-1 space-y-1.5">
                <div className="flex min-w-0 flex-wrap items-center gap-2 text-sm">
                    <Loader2 className="size-4 shrink-0 animate-spin text-sky-500" />
                    <span className="min-w-0 truncate font-semibold" title={log.request_model_name}>
                        {log.request_model_name}
                    </span>
                    <Badge variant="secondary" className="shrink-0">{t(retrying ? 'retrying' : 'running')}</Badge>
                    {log.channel_name ? (
                        <span className="truncate text-xs text-muted-foreground">{log.channel_name}</span>
                    ) : null}
                </div>
                <div className="flex flex-wrap gap-x-3 gap-y-1 text-xs tabular-nums text-muted-foreground">
                    <span>{t('duration')} {formatDurationCompact(log.use_time)}</span>
                    {log.ftut > 0 && <span>{t('firstToken')} {formatDurationCompact(log.ftut)}</span>}
                    {charsPerSecond && <span>{t('liveSpeed', { value: charsPerSecond })}</span>}
                    {(log.total_attempts ?? 0) > 0 && <span>{log.total_attempts} {t('attempts')}</span>}
                </div>
            </div>
            {log.id > 0 && (
                <button
                    type="button"
                    className="shrink-0 rounded-xl border border-border px-3 py-1.5 text-xs sm:text-sm text-destructive hover:bg-destructive/10 disabled:opacity-50"
                    disabled={cancelRequest.isPending || cancelRequest.isSuccess}
                    onClick={() => cancelRequest.mutate(log.id, {
                        onError: () => toast.error(t('cancelRequestFailed')),
                    })}
                >
                    {t(cancelRequest.isSuccess ? 'cancelling' : 'cancelRequest')}
                </button>
            )}
        </article>
    );
});

/**
 * 轻量列表态日志卡片：
 * - 不内嵌 MorphingDialog / MotionConfig / Tooltip，大幅降低虚拟滚动挂载与重绘开销
 * - 移动端采用 100% 宽度 2x2 指标网格 + 独立 flex-wrap 缓存/思考胶囊条，彻底避免窄屏溢出
 */
export const LogCard = memo(function LogCard({
    log,
    onSelect,
}: {
    log: RelayLog;
    onSelect: (log: RelayLog, triggerEl?: HTMLButtonElement | null) => void;
}) {
    const t = useTranslations('log.card');
    const locale = useLocale();
    const displayActualModelName = useMemo(
        () => log.actual_model_name?.trim() || log.request_model_name?.trim() || '',
        [log.actual_model_name, log.request_model_name],
    );
    const { Avatar: ModelAvatar, color: brandColor } = useMemo(
        () => getModelIcon(displayActualModelName),
        [displayActualModelName]
    );
    const channelBadgeStyle = useMemo(() => getSafeBrandBadgeStyle(brandColor), [brandColor]);
    const requestAPIKeyName = log.request_api_key_name?.trim() ?? '';

    const hasError = !!log.error;
    const hasMultipleAttempts = (log.attempts?.length ?? 0) > 1;
    const attemptCount = log.total_attempts || log.attempts?.length || 0;
    const hasSticky = log.attempts?.some((attempt) => attempt.sticky) ?? false;
    const showActualModel = Boolean(displayActualModelName && displayActualModelName !== log.request_model_name);

    const hasCache = hasCacheTokens(log);
    const hasCacheRead = log.cache_read_tokens != null && log.cache_read_tokens > 0;
    const hasCacheWrite = log.cache_write_tokens != null && log.cache_write_tokens > 0;
    const showCacheHitRate = log.cache_read_tokens != null;
    const reasoningEffort = log.reasoning_effort?.trim() ?? '';
    const showSecondaryRow = hasCacheRead || hasCacheWrite || showCacheHitRate || Boolean(reasoningEffort);

    return (
        <button
            type="button"
            aria-haspopup="dialog"
            onClick={(event) => onSelect(log, event.currentTarget)}
            className={cn(
                'group block w-full overflow-hidden rounded-2xl border bg-card p-3 text-left transition-[transform,border-color,background-color,box-shadow] duration-150 ease-out sm:rounded-3xl sm:p-4',
                'hover:border-primary/35 active:scale-[0.985] active:bg-muted/40 md:hover:-translate-y-0.5 md:hover:shadow-md focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/60',
                hasError ? 'border-destructive/40 bg-destructive/[0.025]' : 'border-border',
            )}
        >
            {/* 顶栏：左侧模型与路由信息，右侧费用与时间 */}
            <div className="flex min-w-0 items-start justify-between gap-2.5">
                <div className="flex min-w-0 flex-1 items-start gap-2.5 sm:gap-3">
                    <div className="mt-0.5 shrink-0">
                        <ModelAvatar size={32} />
                    </div>
                    <div className="min-w-0 flex-1 space-y-1">
                        <div className="flex min-w-0 items-center gap-1.5">
                            <span
                                className="min-w-0 truncate text-[13px] font-semibold leading-5 text-card-foreground sm:text-sm"
                                title={log.request_model_name}
                            >
                                {log.request_model_name}
                            </span>
                            {hasSticky ? (
                                <Pin className="size-3 shrink-0 text-amber-500" />
                            ) : null}
                            {hasError ? (
                                <span className="size-1.5 shrink-0 rounded-full bg-destructive" aria-hidden="true" />
                            ) : null}
                        </div>

                        <div className="flex min-w-0 flex-wrap items-center gap-1.5 text-[11px] leading-4">
                            <Badge
                                variant="secondary"
                                className="h-5 max-w-full shrink-0 gap-1 px-1.5 py-0 text-[11px] font-medium"
                                style={channelBadgeStyle}
                            >
                                {hasMultipleAttempts ? (
                                    <RotateCw className="size-2.5 shrink-0 opacity-80" />
                                ) : null}
                                <span className="truncate max-w-[10rem] sm:max-w-[16rem]">{log.channel_name}</span>
                                {hasMultipleAttempts ? (
                                    <span className="shrink-0 tabular-nums opacity-80">×{attemptCount}</span>
                                ) : null}
                            </Badge>

                            {showActualModel ? (
                                <span
                                    className="inline-flex min-w-0 max-w-full items-center gap-1 text-muted-foreground"
                                    title={displayActualModelName}
                                >
                                    <ArrowRight className="size-3 shrink-0 opacity-50" />
                                    <span className="truncate max-w-[10rem] sm:max-w-[18rem]">{displayActualModelName}</span>
                                </span>
                            ) : null}

                            <WSModeBadge log={log} interactive={false} />

                            {requestAPIKeyName ? (
                                <span
                                    className="inline-flex max-w-[9rem] sm:max-w-[14rem] items-center gap-1 rounded-md bg-muted/60 px-1.5 py-0.5 text-muted-foreground"
                                    title={requestAPIKeyName}
                                >
                                    <KeyRound className="size-2.5 shrink-0 text-orange-500" />
                                    <span className="truncate">{requestAPIKeyName}</span>
                                </span>
                            ) : null}
                        </div>
                    </div>
                </div>

                <div className="flex shrink-0 flex-col items-end gap-0.5 text-right tabular-nums">
                    <span
                        className="inline-flex items-center gap-0.5 text-xs font-semibold text-emerald-600 dark:text-emerald-400 sm:text-[13px]"
                        title={`${t('cost')} ${Number(log.cost).toFixed(6)}`}
                    >
                        <DollarSign className="size-3 shrink-0" />
                        <span>{Number(log.cost).toFixed(6)}</span>
                    </span>
                    <span className="inline-flex items-center gap-1 text-[11px] text-muted-foreground">
                        <Clock className="size-2.5 shrink-0 opacity-70" />
                        <span>{formatTime(log.time, locale)}</span>
                    </span>
                </div>
            </div>

            {/* 核心 4 项指标网格：占满 100% 卡片宽度，双行结构保证任何窄屏与语种均不截断不溢出 */}
            <div className="mt-2.5 grid grid-cols-2 gap-1.5 tabular-nums sm:mt-3 sm:grid-cols-4 sm:gap-2">
                <div className="min-w-0 rounded-xl bg-muted/40 px-2.5 py-1.5">
                    <div className="flex items-center gap-1 text-[10px] text-muted-foreground sm:text-[11px]">
                        <ArrowDownToLine className={cn('size-3 shrink-0', hasCache ? 'text-sky-500' : 'text-green-500')} />
                        <span className="truncate">{t(log.bill_input_tokens == null ? 'input' : 'uncachedInput')}</span>
                    </div>
                    <div className="mt-0.5 truncate text-xs font-semibold text-card-foreground sm:text-[13px]">
                        {getHeadlineInputTokens(log).toLocaleString()}
                    </div>
                </div>

                <div className="min-w-0 rounded-xl bg-muted/40 px-2.5 py-1.5">
                    <div className="flex items-center gap-1 text-[10px] text-muted-foreground sm:text-[11px]">
                        <ArrowUpFromLine className="size-3 shrink-0 text-purple-500" />
                        <span className="truncate">{t('output')}</span>
                    </div>
                    <div className="mt-0.5 truncate text-xs font-semibold text-card-foreground sm:text-[13px]">
                        {log.output_tokens.toLocaleString()}
                    </div>
                </div>

                <div className="min-w-0 rounded-xl bg-muted/40 px-2.5 py-1.5">
                    <div className="flex items-center gap-1 text-[10px] text-muted-foreground sm:text-[11px]">
                        <Zap className="size-3 shrink-0 text-amber-500" />
                        <span className="truncate">{t('duration')}</span>
                    </div>
                    <div className="mt-0.5 truncate text-xs font-semibold text-card-foreground sm:text-[13px]">
                        {formatDurationCompact(log.ftut)} / {formatDurationCompact(log.use_time)}
                    </div>
                </div>

                <div className="min-w-0 rounded-xl bg-muted/40 px-2.5 py-1.5">
                    <div className="flex items-center gap-1 text-[10px] text-muted-foreground sm:text-[11px]">
                        <Gauge className="size-3 shrink-0 text-cyan-500" />
                        <span className="truncate">{t('tps')}</span>
                    </div>
                    <div className="mt-0.5 truncate text-xs font-semibold text-card-foreground sm:text-[13px]">
                        {formatTPS(log.tps)}
                    </div>
                </div>
            </div>

            {/* 独立缓存与思考强度胶囊条：自动折行，彻底防止缓存读取超出卡片边界 */}
            {showSecondaryRow ? (
                <div className="mt-2 flex flex-wrap items-center gap-1.5 text-[11px] tabular-nums">
                    {hasCacheRead ? (
                        <span className="inline-flex max-w-full items-center gap-1 rounded-lg border border-sky-500/20 bg-sky-500/10 px-2 py-0.5 font-medium text-sky-600 dark:text-sky-400">
                            <span className="truncate">{t('cacheRead')}</span>
                            <span className="shrink-0 font-semibold">{formatCompactTokenCount(log.cache_read_tokens!)}</span>
                        </span>
                    ) : null}
                    {hasCacheWrite ? (
                        <span className="inline-flex max-w-full items-center gap-1 rounded-lg border border-teal-500/20 bg-teal-500/10 px-2 py-0.5 font-medium text-teal-600 dark:text-teal-400">
                            <span className="truncate">{t('cacheWrite')}</span>
                            <span className="shrink-0 font-semibold">{formatCompactTokenCount(log.cache_write_tokens!)}</span>
                        </span>
                    ) : null}
                    {showCacheHitRate ? (
                        <span className="inline-flex max-w-full items-center gap-1 rounded-lg border border-border/60 bg-muted/50 px-2 py-0.5 text-muted-foreground">
                            <span className="truncate">{t('cacheHitRate')}</span>
                            <span className="shrink-0 font-semibold text-card-foreground">{getCacheHitRate(log)}</span>
                        </span>
                    ) : null}
                    {reasoningEffort ? (
                        <span className="inline-flex max-w-full items-center gap-1 rounded-lg border border-indigo-500/20 bg-indigo-500/10 px-2 py-0.5 font-medium text-indigo-600 dark:text-indigo-400">
                            <Brain className="size-3 shrink-0" />
                            <span className="truncate">{t('reasoningEffort')}</span>
                            <span className="shrink-0 font-semibold">{reasoningEffort}</span>
                        </span>
                    ) : null}
                </div>
            ) : null}

            {/* 错误摘要 */}
            {hasError ? (
                <div className="mt-2 flex items-start gap-1.5 overflow-hidden rounded-xl border border-destructive/20 bg-destructive/10 px-2.5 py-2">
                    <AlertCircle className="mt-0.5 size-3.5 shrink-0 text-destructive" />
                    <p className="min-w-0 flex-1 text-xs leading-relaxed text-destructive line-clamp-2 wrap-break-word">
                        {sanitizeErrorMessage(log.error)}
                    </p>
                </div>
            ) : null}
        </button>
    );
});

function LogDetailDialogBody({
    log,
    siteTargets,
    pendingDisableKey = null,
    onRequestDisableTarget,
}: {
    log: RelayLog;
    siteTargets: LogSiteActionTargets | null;
    pendingDisableKey?: string | null;
    onRequestDisableTarget?: (target: LogSiteActionTarget) => void;
}) {
    const t = useTranslations('log.card');
    const locale = useLocale();
    const displayActualModelName = useMemo(
        () => log.actual_model_name?.trim() || log.request_model_name?.trim() || '',
        [log.actual_model_name, log.request_model_name],
    );
    const { Avatar: ModelAvatar, color: brandColor } = useMemo(
        () => getModelIcon(displayActualModelName),
        [displayActualModelName]
    );
    const channelBadgeStyle = useMemo(() => getSafeBrandBadgeStyle(brandColor), [brandColor]);
    const requestAPIKeyName = log.request_api_key_name?.trim() ?? '';

    const hasError = !!log.error;
    const hasAttempts = (log.attempts?.length ?? 0) > 0;
    const hasMultipleAttempts = (log.attempts?.length ?? 0) > 1;
    const diagnosticPanelId = useId();
    const mobilePaneIndicatorId = useId();
    const [isDiagnosticExpanded, setIsDiagnosticExpanded] = useState(false);
    const [mobilePane, setMobilePane] = useState<'request' | 'response'>('request');
    const [detailLog, setDetailLog] = useState<RelayLog | null>(null);
    const [detailLoading, setDetailLoading] = useState(true);

    const attemptTargets = siteTargets?.attempt_targets ?? [];
    const legacyErrorTarget = siteTargets?.legacy_error_target ?? null;
    const showDiagnosticPanel = hasError || hasAttempts;
    const diagnosticTitle = hasAttempts ? t('retryDetails') : t('errorInfo');
    const DiagnosticIcon = hasAttempts ? RotateCw : AlertCircle;
    const displayLog = detailLog ?? log;

    const mergedAttemptsWithIndex = useMemo(() => {
        if (!log.attempts?.length) return [];
        const merged: Array<MergedAttempt & { originalIndex: number }> = [];
        for (let i = 0; i < log.attempts.length; i++) {
            const a = log.attempts[i];
            const last = merged[merged.length - 1];
            if (
                last
                && last.channel_id === a.channel_id
                && last.channel_key_id === a.channel_key_id
                && last.key_remark === a.key_remark
                && last.model_name === a.model_name
                && last.status === a.status
                && (last.msg ?? '') === (a.msg ?? '')
            ) {
                last.repeat += 1;
                last.lastAttemptNum = a.attempt_num;
                last.totalDuration += a.duration;
                continue;
            }
            merged.push({
                ...a,
                repeat: 1,
                lastAttemptNum: a.attempt_num,
                totalDuration: a.duration,
                originalIndex: i,
            });
        }
        return merged;
    }, [log.attempts]);

    useEffect(() => {
        let cancelled = false;
        getLogDetail(log.id)
            .then((item) => {
                if (!cancelled) setDetailLog(item);
            })
            .catch((error) => {
                if (!cancelled) {
                    toast.error(error instanceof Error ? error.message : t('loadDetailFailed'));
                }
            })
            .finally(() => {
                if (!cancelled) setDetailLoading(false);
            });
        return () => {
            cancelled = true;
        };
    }, [log.id, t]);

    const openDisableDialog = (target: LogSiteActionTarget) => {
        if (!target.can_disable_model || target.model_disabled) return;
        onRequestDisableTarget?.(target);
    };

    const isDisablePending = (target: LogSiteActionTarget | null) => {
        if (!target || !pendingDisableKey) return false;
        return pendingDisableKey === makeDisableTargetKey(target);
    };

    const hasCacheRead = displayLog.cache_read_tokens != null && displayLog.cache_read_tokens > 0;
    const hasCacheWrite = displayLog.cache_write_tokens != null && displayLog.cache_write_tokens > 0;
    const showCacheHitRate = displayLog.cache_read_tokens != null;

    return (
        <>
            <MorphingDialogClose className="top-3.5 right-4 sm:top-4 sm:right-5 text-muted-foreground hover:text-foreground transition-colors" />
            <MorphingDialogTitle className="mb-3 flex min-w-0 flex-wrap items-center gap-2 pr-10 text-sm sm:pr-14">
                <div className="shrink-0">
                    <ModelAvatar size={26} />
                </div>
                <span className="max-w-full font-semibold text-card-foreground truncate" title={log.request_model_name}>
                    {log.request_model_name}
                </span>
                <ArrowRight className="size-3.5 shrink-0 text-muted-foreground/50" />
                {hasMultipleAttempts ? (
                    <RetryBadgeWithTooltip
                        channelName={log.channel_name}
                        brandColor={brandColor}
                        attempts={log.attempts!}
                    />
                ) : (
                    <Badge
                        variant="secondary"
                        className="h-5 max-w-full shrink-0 text-xs px-1.5 py-0"
                        style={channelBadgeStyle}
                    >
                        <span className="truncate max-w-[12rem]">{log.channel_name}</span>
                    </Badge>
                )}
                {displayActualModelName && displayActualModelName !== log.request_model_name ? (
                    <span className="max-w-full text-muted-foreground truncate" title={displayActualModelName}>
                        {displayActualModelName}
                    </span>
                ) : null}
                {log.attempts?.some((attempt) => attempt.sticky) ? (
                    <Pin className="size-3.5 shrink-0 text-amber-500" />
                ) : null}
                <WSModeBadge log={log} />
            </MorphingDialogTitle>

            <MorphingDialogDescription className="flex-1 min-h-0">
                <div className="flex flex-col min-h-0 h-full gap-3 sm:gap-4">
                    {showDiagnosticPanel ? (
                        <div
                            className={cn(
                                'flex-initial min-h-0 flex flex-col rounded-2xl border overflow-hidden max-h-[42%]',
                                hasError
                                    ? 'bg-destructive/5 border-destructive/20'
                                    : 'bg-secondary/30 border-border/50',
                            )}
                        >
                            <button
                                type="button"
                                aria-expanded={isDiagnosticExpanded}
                                aria-controls={diagnosticPanelId}
                                className={cn(
                                    'flex w-full items-center gap-2 px-3 py-2.5 shrink-0 cursor-pointer select-none text-left hover:bg-muted/50 transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring/60',
                                    hasError && 'hover:bg-destructive/10',
                                )}
                                onClick={() => setIsDiagnosticExpanded((prev) => !prev)}
                            >
                                <DiagnosticIcon className={cn('size-4 shrink-0', hasError ? 'text-destructive' : 'text-muted-foreground')} />
                                <span className={cn('text-sm font-medium', hasError ? 'text-destructive' : 'text-secondary-foreground')}>
                                    {diagnosticTitle}
                                </span>
                                <div className="ml-auto flex items-center gap-2">
                                    {hasAttempts ? (
                                        <Badge
                                            variant="outline"
                                            className={cn(
                                                'text-xs border-0',
                                                hasError
                                                    ? 'bg-destructive/10 text-destructive'
                                                    : 'bg-secondary text-secondary-foreground',
                                            )}
                                        >
                                            {log.total_attempts || log.attempts!.length} {t('attempts')}
                                        </Badge>
                                    ) : null}
                                    <ChevronDown
                                        className={cn(
                                            'size-4 text-muted-foreground transition-transform duration-200',
                                            isDiagnosticExpanded && 'rotate-180',
                                        )}
                                    />
                                </div>
                            </button>

                            <AnimatePresence initial={false}>
                                {isDiagnosticExpanded ? (
                                    <motion.div
                                        id={diagnosticPanelId}
                                        initial={{ height: 0, opacity: 0 }}
                                        animate={{ height: 'auto', opacity: 1 }}
                                        exit={{ height: 0, opacity: 0 }}
                                        transition={{ duration: 0.2, ease: 'easeInOut' }}
                                        className="overflow-hidden flex flex-col min-h-0"
                                    >
                                        <div className="flex-1 overflow-auto p-2.5 md:p-3 flex flex-col gap-3">
                                            {hasError ? (
                                                <div className="relative pl-1">
                                                    <div className="absolute right-0 top-0">
                                                        <CopyIconButton
                                                            text={log.error ?? ''}
                                                            className="p-1 rounded-md text-destructive/60 hover:text-destructive hover:bg-destructive/10 transition-colors"
                                                            copyIconClassName="size-4"
                                                            checkIconClassName="size-4"
                                                        />
                                                    </div>
                                                    <p className="text-xs sm:text-sm text-destructive whitespace-pre-wrap wrap-break-word pr-8 leading-relaxed">
                                                        {sanitizeErrorMessage(log.error)}
                                                    </p>
                                                    {!hasAttempts && legacyErrorTarget ? (
                                                        <div className="mt-3 flex justify-end">
                                                            <AttemptDisableButton
                                                                target={legacyErrorTarget}
                                                                pending={isDisablePending(legacyErrorTarget)}
                                                                onDisable={openDisableDialog}
                                                            />
                                                        </div>
                                                    ) : null}
                                                </div>
                                            ) : null}

                                            {hasAttempts ? (
                                                <div className="flex flex-col gap-2">
                                                    {mergedAttemptsWithIndex.map((attempt, idx) => {
                                                        const statusMeta = getAttemptStatusMeta(attempt.status, t);
                                                        const attemptTarget = attemptTargets[attempt.originalIndex] ?? null;
                                                        const canDisableAttempt = attempt.status === 'failed' && !!attemptTarget?.can_disable_model;
                                                        const sanitizedMsg = sanitizeErrorMessage(attempt.msg);
                                                        const keyLabel = getAttemptKeyLabel(attempt);

                                                        return (
                                                            <div
                                                                key={`${attempt.attempt_num || idx}-${attempt.channel_id}-${attempt.model_name}-${idx}`}
                                                                className={cn(
                                                                    'text-xs p-2.5 rounded-xl border transition-colors flex flex-col gap-2',
                                                                    statusMeta.containerClassName,
                                                                )}
                                                            >
                                                                <div className="flex items-start gap-2">
                                                                    <Badge
                                                                        className={cn(
                                                                            'h-5 shrink-0 px-1.5 text-[10px] font-bold uppercase shadow-none border-0',
                                                                            statusMeta.badgeClassName,
                                                                        )}
                                                                    >
                                                                        {statusMeta.label}
                                                                    </Badge>
                                                                    <div className="min-w-0 flex-1">
                                                                        <div className="flex flex-wrap items-center gap-1.5">
                                                                            <span className="font-semibold text-foreground">
                                                                                {attempt.channel_name}
                                                                            </span>
                                                                            <span className="text-muted-foreground truncate">
                                                                                ({attempt.model_name})
                                                                            </span>
                                                                            {attempt.sticky ? (
                                                                                <Pin className="size-3.5 shrink-0 text-amber-500" />
                                                                            ) : null}
                                                                            {attempt.repeat > 1 ? (
                                                                                <Badge variant="outline" className="h-5 px-1.5 text-[10px] font-semibold tabular-nums">
                                                                                    ×{attempt.repeat}
                                                                                </Badge>
                                                                            ) : null}
                                                                        </div>
                                                                        {keyLabel && (
                                                                            <p className="mt-1 truncate text-muted-foreground" title={keyLabel}>
                                                                                {t('upstreamKey', { key: keyLabel })}
                                                                            </p>
                                                                        )}
                                                                    </div>
                                                                    <div className="ml-auto flex items-center gap-2 shrink-0">
                                                                        <span className="text-muted-foreground tabular-nums font-mono">
                                                                            {formatDuration(attempt.totalDuration)}
                                                                        </span>
                                                                        {canDisableAttempt ? (
                                                                            <AttemptDisableButton
                                                                                target={attemptTarget}
                                                                                pending={isDisablePending(attemptTarget)}
                                                                                onDisable={openDisableDialog}
                                                                            />
                                                                        ) : null}
                                                                    </div>
                                                                </div>
                                                                {sanitizedMsg ? (
                                                                    <div className={cn('pl-2 border-l-2 text-[11px] leading-relaxed whitespace-pre-wrap wrap-break-word', statusMeta.messageClassName)}>
                                                                        {sanitizedMsg}
                                                                    </div>
                                                                ) : null}
                                                            </div>
                                                        );
                                                    })}
                                                </div>
                                            ) : null}
                                        </div>
                                    </motion.div>
                                ) : null}
                            </AnimatePresence>
                        </div>
                    ) : null}

                    {/* 移动端请求/响应切换分段栏，释放整块 JSON 阅读高度 */}
                    <div className="grid grid-cols-2 gap-1.5 rounded-xl bg-muted/50 p-1 md:hidden shrink-0">
                        <button
                            type="button"
                            onClick={() => setMobilePane('request')}
                            className={cn(
                                'relative flex items-center justify-center gap-1.5 rounded-lg px-2.5 py-1.5 text-xs font-medium transition-colors active:scale-[0.98]',
                                mobilePane === 'request'
                                    ? 'text-card-foreground'
                                    : 'text-muted-foreground hover:text-foreground',
                            )}
                        >
                            {mobilePane === 'request' && (
                                <motion.span
                                    layoutId={`log-pane-${mobilePaneIndicatorId}`}
                                    className="absolute inset-0 rounded-lg bg-card shadow-xs"
                                    transition={SPRING.snappy}
                                />
                            )}
                            <Send className="relative z-10 size-3.5 text-green-500 shrink-0" />
                            <span className="relative z-10 truncate">{t('requestContent')}</span>
                            <span className="relative z-10 text-[10px] tabular-nums opacity-75">
                                ({getHeadlineInputTokens(displayLog).toLocaleString()})
                            </span>
                        </button>
                        <button
                            type="button"
                            onClick={() => setMobilePane('response')}
                            className={cn(
                                'relative flex items-center justify-center gap-1.5 rounded-lg px-2.5 py-1.5 text-xs font-medium transition-colors active:scale-[0.98]',
                                mobilePane === 'response'
                                    ? 'text-card-foreground'
                                    : 'text-muted-foreground hover:text-foreground',
                            )}
                        >
                            {mobilePane === 'response' && (
                                <motion.span
                                    layoutId={`log-pane-${mobilePaneIndicatorId}`}
                                    className="absolute inset-0 rounded-lg bg-card shadow-xs"
                                    transition={SPRING.snappy}
                                />
                            )}
                            <MessageSquare className="relative z-10 size-3.5 text-purple-500 shrink-0" />
                            <span className="relative z-10 truncate">{t('responseContent')}</span>
                            <span className="relative z-10 text-[10px] tabular-nums opacity-75">
                                ({displayLog.output_tokens.toLocaleString()})
                            </span>
                        </button>
                    </div>

                    <div className="flex-1 min-h-0 overflow-hidden">
                        <div className="grid grid-cols-1 md:grid-cols-2 gap-4 h-full min-h-0">
                            <div
                                className={cn(
                                    'flex-col rounded-2xl border border-border bg-muted/30 overflow-hidden min-h-0',
                                    mobilePane === 'request' ? 'flex h-full' : 'hidden md:flex',
                                )}
                            >
                                <div className="hidden md:flex items-center gap-2 px-4 py-3 border-b border-border bg-muted/50 shrink-0">
                                    <Send className="size-4 text-green-500" />
                                    <span className="text-sm font-medium text-card-foreground">{t('requestContent')}</span>
                                    <Badge variant="secondary" className="ml-auto text-xs tabular-nums">
                                        {getHeadlineInputTokens(displayLog).toLocaleString()} {t('tokens')}
                                    </Badge>
                                </div>
                                <div className="flex-1 overflow-auto min-h-0 overscroll-contain">
                                    <DeferredJsonContent content={displayLog.request_content} fallbackText={t('noRequestContent')} isLoading={detailLoading} />
                                </div>
                            </div>
                            <div
                                className={cn(
                                    'flex-col rounded-2xl border border-border bg-muted/30 overflow-hidden min-h-0',
                                    mobilePane === 'response' ? 'flex h-full' : 'hidden md:flex',
                                )}
                            >
                                <div className="hidden md:flex items-center gap-2 px-4 py-3 border-b border-border bg-muted/50 shrink-0">
                                    <MessageSquare className="size-4 text-purple-500" />
                                    <span className="text-sm font-medium text-card-foreground">{t('responseContent')}</span>
                                    <Badge variant="secondary" className="ml-auto text-xs tabular-nums">
                                        {displayLog.output_tokens.toLocaleString()} {t('tokens')}
                                    </Badge>
                                </div>
                                <div className="flex-1 overflow-auto min-h-0 overscroll-contain">
                                    <DeferredJsonContent content={displayLog.response_content} fallbackText={t('noResponseContent')} isLoading={detailLoading} />
                                </div>
                            </div>
                        </div>
                    </div>
                </div>
            </MorphingDialogDescription>

            <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 pt-3 sm:pt-4 mt-auto text-xs tabular-nums text-muted-foreground shrink-0 border-t border-border/60">
                <div className="flex items-center gap-1.5">
                    <Clock className="size-3.5 shrink-0" />
                    <span>{formatTime(log.time, locale)}</span>
                </div>
                {requestAPIKeyName ? (
                    <div className="flex min-w-0 max-w-full items-center gap-1.5">
                        <KeyRound className="size-3.5 shrink-0 text-orange-500" />
                        <span className="truncate" title={requestAPIKeyName}>
                            {requestAPIKeyName}
                        </span>
                    </div>
                ) : null}
                <div className="flex items-center gap-1.5">
                    <Zap className="size-3.5 shrink-0 text-amber-500" />
                    <span>{t('duration')}: {formatDurationCompact(log.ftut)} / {formatDurationCompact(log.use_time)}</span>
                </div>
                {hasCacheRead ? (
                    <span className="inline-flex items-center gap-1 rounded-md bg-sky-500/10 px-1.5 py-0.5 font-medium text-sky-600 dark:text-sky-400">
                        {t('cacheRead')}: {formatCompactTokenCount(displayLog.cache_read_tokens!)}
                    </span>
                ) : null}
                {hasCacheWrite ? (
                    <span className="inline-flex items-center gap-1 rounded-md bg-teal-500/10 px-1.5 py-0.5 font-medium text-teal-600 dark:text-teal-400">
                        {t('cacheWrite')}: {formatCompactTokenCount(displayLog.cache_write_tokens!)}
                    </span>
                ) : null}
                {showCacheHitRate ? (
                    <span>{t('cacheHitRate')}: {getCacheHitRate(displayLog)}</span>
                ) : null}
                <div className="flex items-center gap-1.5">
                    <Brain className="size-3.5 shrink-0 text-indigo-500" />
                    <span>{t('reasoningEffort')}: {log.reasoning_effort || '—'}</span>
                </div>
                <div className="flex items-center gap-1.5">
                    <Gauge className="size-3.5 shrink-0 text-cyan-500" />
                    <span>{t('tps')}: {formatTPS(log.tps)}</span>
                </div>
                <div className="flex items-center gap-1.5">
                    <DollarSign className="size-3.5 shrink-0 text-emerald-500" />
                    <span className="font-medium text-emerald-600 dark:text-emerald-400">
                        {t('cost')}: {Number(log.cost).toFixed(6)}
                    </span>
                </div>
            </div>
        </>
    );
}

/**
 * 页面级单实例日志详情弹窗：彻底替代每张 LogCard 各自维护一份 MorphingDialog/Portal 的高开销模式
 */
export function LogDetailDialog({
    log,
    open,
    onOpenChange,
    returnFocusRef,
    siteTargets,
    pendingDisableKey = null,
    onRequestDisableTarget,
}: {
    log: RelayLog | null;
    open: boolean;
    onOpenChange: (open: boolean) => void;
    returnFocusRef?: RefObject<HTMLElement | null>;
    siteTargets: LogSiteActionTargets | null;
    pendingDisableKey?: string | null;
    onRequestDisableTarget?: (target: LogSiteActionTarget) => void;
}) {
    return (
        <MorphingDialog
            open={open && log !== null}
            onOpenChange={onOpenChange}
            disableLayoutAnimation
            returnFocusRef={returnFocusRef}
        >
            <MorphingDialogContainer>
                <MorphingDialogContent className="relative flex h-[calc(100dvh-1rem)] w-[calc(100vw-1rem)] max-w-6xl flex-col overflow-hidden rounded-2xl bg-card px-3.5 py-3.5 text-card-foreground sm:h-[calc(100dvh-2rem)] sm:w-[calc(100vw-2rem)] sm:rounded-3xl sm:px-6 sm:py-4 md:w-[82vw]">
                    {log ? (
                        <LogDetailDialogBody
                            key={log.id}
                            log={log}
                            siteTargets={siteTargets}
                            pendingDisableKey={pendingDisableKey}
                            onRequestDisableTarget={onRequestDisableTarget}
                        />
                    ) : null}
                </MorphingDialogContent>
            </MorphingDialogContainer>
        </MorphingDialog>
    );
}
