'use client';

import type { CSSProperties } from 'react';
import { Check, Loader, Trash2, X } from 'lucide-react';
import { motion } from 'motion/react';
import { useTranslations } from 'next-intl';
import { Input } from '@/components/ui/input';
import { cn } from '@/lib/utils';

export type ModelEditValues = {
    input: string;
    output: string;
    cache_read: string;
    cache_write: string;
};

// 根据品牌色亮度自动选择高对比度文字颜色（覆盖 #000000 与 #FFFFFF 等极端品牌色）
function getReadableBrandButtonStyle(brandColor: string): CSSProperties | undefined {
    const hex = brandColor.trim();
    const match = /^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$/.exec(hex);
    if (!match) return undefined;

    const raw = match[1];
    const full = raw.length === 3
        ? raw.split('').map((c) => c + c).join('')
        : raw;
    const r = Number.parseInt(full.slice(0, 2), 16);
    const g = Number.parseInt(full.slice(2, 4), 16);
    const b = Number.parseInt(full.slice(4, 6), 16);
    const luminance = 0.2126 * r + 0.7152 * g + 0.0722 * b;

    if (luminance > 170) {
        return {
            backgroundColor: hex,
            color: '#111827',
            border: '1px solid rgba(17, 24, 39, 0.16)',
        };
    }
    return {
        backgroundColor: hex,
        color: '#ffffff',
    };
}

type ModelDeleteOverlayProps = {
    layoutId?: string;
    isPending: boolean;
    onCancel: () => void;
    onConfirm: () => void;
};

export function ModelDeleteOverlay({
    layoutId,
    isPending,
    onCancel,
    onConfirm,
}: ModelDeleteOverlayProps) {
    const t = useTranslations('model.overlay');
    return (
        <motion.div
            layoutId={layoutId}
            initial={layoutId ? undefined : { opacity: 0 }}
            animate={{ opacity: 1 }}
            exit={layoutId ? undefined : { opacity: 0 }}
            className="absolute inset-0 z-10 flex items-center justify-center gap-3 bg-destructive p-4 rounded-2xl"
            transition={layoutId ? { type: 'spring', stiffness: 400, damping: 30 } : { duration: 0.12 }}
        >
            <button
                type="button"
                onClick={onCancel}
                className="h-9 px-4 flex items-center justify-center gap-1.5 rounded-xl bg-destructive-foreground/20 text-destructive-foreground text-sm font-medium transition-all hover:bg-destructive-foreground/30 active:scale-[0.98]"
            >
                <X className="size-4" />
                {t('cancel')}
            </button>
            <button
                type="button"
                onClick={onConfirm}
                disabled={isPending}
                className="h-9 px-4 flex items-center justify-center gap-1.5 rounded-xl bg-destructive-foreground text-destructive text-sm font-medium transition-all hover:bg-destructive-foreground/90 active:scale-[0.98] disabled:opacity-50 disabled:cursor-not-allowed"
            >
                {isPending ? (
                    <Loader className="size-4 animate-spin" />
                ) : (
                    <Trash2 className="size-4" />
                )}
                {isPending ? t('deleting') : t('confirmDelete')}
            </button>
        </motion.div>
    );
}

type ModelEditFormBodyProps = {
    brandColor: string;
    editValues: ModelEditValues;
    isPending: boolean;
    onChange: (next: ModelEditValues) => void;
    onCancel: () => void;
    onSave: () => void;
};

export function ModelEditFormBody({
    brandColor,
    editValues,
    isPending,
    onChange,
    onCancel,
    onSave,
}: ModelEditFormBodyProps) {
    const t = useTranslations('model.overlay');
    const saveButtonStyle = getReadableBrandButtonStyle(brandColor);

    return (
        <>
            <div className="grid grid-cols-2 gap-2.5 sm:gap-2">
                <label className="grid gap-1 text-xs text-muted-foreground">
                    {t('input')}
                    <Input
                        type="number"
                        step="any"
                        inputMode="decimal"
                        value={editValues.input}
                        onChange={(e) => onChange({ ...editValues, input: e.target.value })}
                        className="h-10 sm:h-9 text-base sm:text-sm rounded-xl"
                    />
                </label>
                <label className="grid gap-1 text-xs text-muted-foreground">
                    {t('output')}
                    <Input
                        type="number"
                        step="any"
                        inputMode="decimal"
                        value={editValues.output}
                        onChange={(e) => onChange({ ...editValues, output: e.target.value })}
                        className="h-10 sm:h-9 text-base sm:text-sm rounded-xl"
                    />
                </label>
                <label className="grid gap-1 text-xs text-muted-foreground">
                    {t('cacheRead')}
                    <Input
                        type="number"
                        step="any"
                        inputMode="decimal"
                        value={editValues.cache_read}
                        onChange={(e) => onChange({ ...editValues, cache_read: e.target.value })}
                        className="h-10 sm:h-9 text-base sm:text-sm rounded-xl"
                    />
                </label>
                <label className="grid gap-1 text-xs text-muted-foreground">
                    {t('cacheWrite')}
                    <Input
                        type="number"
                        step="any"
                        inputMode="decimal"
                        value={editValues.cache_write}
                        onChange={(e) => onChange({ ...editValues, cache_write: e.target.value })}
                        className="h-10 sm:h-9 text-base sm:text-sm rounded-xl"
                    />
                </label>
            </div>

            <div className="flex gap-2 pt-2 mt-3">
                <button
                    type="button"
                    onClick={onCancel}
                    disabled={isPending}
                    className="flex-1 h-10 sm:h-9 flex items-center justify-center gap-1.5 rounded-xl bg-muted text-muted-foreground text-sm font-medium transition-all hover:bg-muted/80 active:scale-[0.98] disabled:opacity-50"
                >
                    <X className="size-4" />
                    {t('cancel')}
                </button>
                <button
                    type="button"
                    onClick={onSave}
                    disabled={isPending}
                    className={cn(
                        'flex-1 h-10 sm:h-9 flex items-center justify-center gap-1.5 rounded-xl text-sm font-medium transition-all active:scale-[0.98] disabled:opacity-50',
                        !saveButtonStyle && 'bg-primary text-primary-foreground',
                    )}
                    style={saveButtonStyle}
                >
                    {isPending ? <Loader className="size-4 animate-spin" /> : <Check className="size-4" />}
                    {t('save')}
                </button>
            </div>
        </>
    );
}

type ModelEditOverlayProps = {
    layoutId: string;
    modelName: string;
    brandColor: string;
    editValues: ModelEditValues;
    isPending: boolean;
    onChange: (next: ModelEditValues) => void;
    onCancel: () => void;
    onSave: () => void;
};

export function ModelEditOverlay({
    layoutId,
    modelName,
    brandColor,
    editValues,
    isPending,
    onChange,
    onCancel,
    onSave,
}: ModelEditOverlayProps) {
    return (
        <motion.div
            layoutId={layoutId}
            className="absolute inset-x-0 top-0 z-20 flex flex-col bg-card p-5 rounded-3xl border border-border shadow-sm"
            transition={{ type: 'spring', stiffness: 400, damping: 30 }}
        >
            <h3 className="text-sm font-semibold text-card-foreground line-clamp-1 mb-3">
                {modelName}
            </h3>

            <ModelEditFormBody
                brandColor={brandColor}
                editValues={editValues}
                isPending={isPending}
                onChange={onChange}
                onCancel={onCancel}
                onSave={onSave}
            />
        </motion.div>
    );
}