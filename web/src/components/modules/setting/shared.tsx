'use client';

import { useCallback, useEffect, useRef, useState } from 'react';
import { useTranslations } from 'next-intl';
import { HelpCircle, type LucideIcon } from 'lucide-react';
import { useSettingList, useSetSetting } from '@/api/endpoints/setting';
import { toast } from '@/components/common/Toast';
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover';
import { cn } from '@/lib/utils';
import type { ApiError } from '@/api/types';

// 文本/数字设置项的本地编辑状态。
// 仅首次拿到数据时回填：useSettingList 每 30s 轮询、保存成功又会 invalidate，
// 反复回填会覆盖正在编辑但尚未保存的输入。
// 回填经 queueMicrotask 延迟：lint 规则 react-hooks/set-state-in-effect 禁止 effect 内同步 setState。
// mirrorKeys 用于一个输入同时写多个 key（需传模块级常量保持引用稳定），回显以 key 为准。
export function useSettingField(key: string, mirrorKeys?: readonly string[]) {
    const t = useTranslations('setting');
    const { data: settings } = useSettingList();
    const setSetting = useSetSetting();

    const [value, setValue] = useState('');
    const initial = useRef('');
    const initialized = useRef(false);

    useEffect(() => {
        if (!settings || initialized.current) return;
        const found = settings.find((s) => s.key === key);
        if (found) {
            queueMicrotask(() => setValue(found.value));
            initial.current = found.value;
        }
        initialized.current = true;
    }, [settings, key]);

    const commit = useCallback(async (next: string) => {
        setValue(next);
        if (next === initial.current) return;
        try {
            await Promise.all(
                [key, ...(mirrorKeys ?? [])].map((k) => setSetting.mutateAsync({ key: k, value: next }))
            );
            toast.success(t('saved'));
            initial.current = next;
        } catch (error) {
            toast.error(t('saveFailed'), { description: (error as ApiError)?.message });
            setValue(initial.current);
        }
    }, [key, mirrorKeys, setSetting, t]);

    const save = useCallback(() => commit(value), [commit, value]);

    return { value, setValue, save, commit };
}

// 开关型设置项：切换立即保存，失败回滚。
export function useSettingToggle(key: string) {
    const t = useTranslations('setting');
    const { data: settings } = useSettingList();
    const setSetting = useSetSetting();

    const [enabled, setEnabled] = useState(false);
    const initial = useRef(false);
    const initialized = useRef(false);

    useEffect(() => {
        if (!settings || initialized.current) return;
        const found = settings.find((s) => s.key === key);
        if (found) {
            const v = found.value === 'true';
            queueMicrotask(() => setEnabled(v));
            initial.current = v;
        }
        initialized.current = true;
    }, [settings, key]);

    const toggle = useCallback((checked: boolean) => {
        setEnabled(checked);
        setSetting.mutate(
            { key, value: checked ? 'true' : 'false' },
            {
                onSuccess: () => {
                    toast.success(t('saved'));
                    initial.current = checked;
                },
                onError: () => {
                    setEnabled(initial.current);
                    toast.error(t('saveFailed'));
                },
            }
        );
    }, [key, setSetting, t]);

    return { enabled, toggle };
}

export function SettingHelpTip({ children }: { children: React.ReactNode }) {
    return (
        <Popover>
            <PopoverTrigger asChild>
                <button
                    type="button"
                    aria-label="Help"
                    className="inline-flex size-6 shrink-0 items-center justify-center rounded-full text-muted-foreground transition-colors hover:bg-muted/70 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                >
                    <HelpCircle className="size-4" />
                </button>
            </PopoverTrigger>
            <PopoverContent
                align="start"
                side="bottom"
                sideOffset={6}
                className="w-72 max-w-[calc(100vw-2rem)] rounded-2xl border border-border/70 bg-popover p-3 text-xs leading-relaxed text-popover-foreground shadow-lg"
            >
                <span className="block text-wrap">{children}</span>
            </PopoverContent>
        </Popover>
    );
}

export function SettingCard({ icon: Icon, title, tooltip, children }: {
    icon: LucideIcon;
    title: string;
    tooltip?: React.ReactNode;
    children: React.ReactNode;
}) {
    return (
        <div className="min-w-0 rounded-2xl sm:rounded-3xl border border-border bg-card p-4 sm:p-6 space-y-4 sm:space-y-5">
            <h2 className="text-base sm:text-lg font-bold text-card-foreground flex items-center gap-2">
                <Icon className="h-5 w-5 shrink-0" />
                <span className="min-w-0 truncate">{title}</span>
                {tooltip && <SettingHelpTip>{tooltip}</SettingHelpTip>}
            </h2>
            {children}
        </div>
    );
}

export function SettingRow({ icon: Icon, label, tooltip, inline = false, children }: {
    icon?: LucideIcon;
    label: string;
    tooltip?: React.ReactNode;
    inline?: boolean;
    children: React.ReactNode;
}) {
    return (
        <div
            className={cn(
                inline
                    ? 'flex items-center justify-between gap-3'
                    : 'flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between sm:gap-4',
            )}
        >
            <div className="flex min-w-0 items-center gap-2.5 sm:gap-3">
                {Icon && <Icon className="h-4.5 w-4.5 sm:h-5 sm:w-5 shrink-0 text-muted-foreground" />}
                <span className="text-sm font-medium leading-snug">{label}</span>
                {tooltip && <SettingHelpTip>{tooltip}</SettingHelpTip>}
            </div>
            <div className={cn(!inline && 'w-full sm:w-auto sm:shrink-0')}>{children}</div>
        </div>
    );
}

// 合并卡片内的小节标题：上边框分隔 + 标题 + 可选说明
export function SettingSection({ title, tooltip }: { title: string; tooltip?: React.ReactNode }) {
    return (
        <div className="flex items-center gap-2 border-t border-border pt-4 text-sm font-semibold text-card-foreground">
            {title}
            {tooltip && <SettingHelpTip>{tooltip}</SettingHelpTip>}
        </div>
    );
}
