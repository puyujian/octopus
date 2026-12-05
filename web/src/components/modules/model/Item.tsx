'use client';

import { memo, useCallback, useEffect, useId, useMemo, useRef, useState } from 'react';
import { Pencil, Trash2, ArrowDownToLine, ArrowUpFromLine } from 'lucide-react';
import { motion, AnimatePresence } from 'motion/react';
import { useTranslations } from 'next-intl';
import { useUpdateModel, useDeleteModel, type LLMInfo } from '@/api/endpoints/model';
import { getModelIcon } from '@/lib/model-icons';
import { toast } from '@/components/common/Toast';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/animate-ui/components/animate/tooltip';
import { Dialog, DialogContent, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { useIsMobile } from '@/hooks/use-mobile';
import { ModelDeleteOverlay, ModelEditFormBody, ModelEditOverlay } from './ItemOverlays';
import { cn } from '@/lib/utils';
import { createPortal } from 'react-dom';

interface ModelItemProps {
    model: LLMInfo;
    layout?: 'grid' | 'list';
}

export const ModelItem = memo(function ModelItem({ model, layout = 'grid' }: ModelItemProps) {
    const t = useTranslations('model');
    const isMobile = useIsMobile();
    const isListLayout = layout === 'list';
    const [isEditOpen, setIsEditOpen] = useState(false);
    const [confirmDelete, setConfirmDelete] = useState(false);
    const [overlayRect, setOverlayRect] = useState<{ top: number; left: number; width: number } | null>(null);
    const instanceId = useId();
    const editLayoutId = `edit-btn-${model.name}-${instanceId}`;
    const deleteLayoutId = `delete-btn-${model.name}-${instanceId}`;
    const cardRef = useRef<HTMLElement | null>(null);
    const editButtonRef = useRef<HTMLButtonElement | null>(null);
    const editOverlayRef = useRef<HTMLDivElement | null>(null);
    const [editValues, setEditValues] = useState(() => ({
        input: model.input.toString(),
        output: model.output.toString(),
        cache_read: model.cache_read.toString(),
        cache_write: model.cache_write.toString(),
    }));

    const updateModel = useUpdateModel();
    const deleteModel = useDeleteModel();

    const { Avatar: ModelAvatar, color: brandColor } = useMemo(() => getModelIcon(model.name), [model.name]);

    const updateOverlayRect = useCallback(() => {
        const card = cardRef.current;
        if (!card) return;
        const rect = card.getBoundingClientRect();
        setOverlayRect((prev) => {
            if (prev && prev.top === rect.top && prev.left === rect.left && prev.width === rect.width) {
                return prev;
            }
            return { top: rect.top, left: rect.left, width: rect.width };
        });
    }, []);

    const closeEdit = useCallback(() => {
        setIsEditOpen(false);
    }, []);

    const handleEditClick = () => {
        setConfirmDelete(false);
        setEditValues({
            input: model.input.toString(),
            output: model.output.toString(),
            cache_read: model.cache_read.toString(),
            cache_write: model.cache_write.toString(),
        });
        if (!isMobile) {
            // Ensure first open already has anchor geometry so layout animation can run.
            updateOverlayRect();
        }
        setIsEditOpen(true);
    };

    const handleCancelEdit = () => {
        closeEdit();
    };

    const handleSaveEdit = () => {
        updateModel.mutate({
            name: model.name,
            input: parseFloat(editValues.input) || 0,
            output: parseFloat(editValues.output) || 0,
            cache_read: parseFloat(editValues.cache_read) || 0,
            cache_write: parseFloat(editValues.cache_write) || 0,
        }, {
            onSuccess: () => {
                closeEdit();
                toast.success(t('toast.updated'));
            },
            onError: (error) => {
                toast.error(t('toast.updateFailed'), { description: error.message });
            }
        });
    };

    const handleDeleteClick = () => {
        closeEdit();
        setConfirmDelete(true);
    };
    const handleCancelDelete = () => setConfirmDelete(false);
    const handleConfirmDelete = () => {
        deleteModel.mutate(model.name, {
            onSuccess: () => {
                setConfirmDelete(false);
                toast.success(t('toast.deleted'));
            },
            onError: (error) => {
                setConfirmDelete(false);
                toast.error(t('toast.deleteFailed'), { description: error.message });
            }
        });
    };

    useEffect(() => {
        if (!isEditOpen || isMobile) return;

        const handlePointerDown = (event: PointerEvent) => {
            const target = event.target as Node | null;
            if (!target) return;
            if (editOverlayRef.current?.contains(target)) return;
            if (editButtonRef.current?.contains(target)) return;
            closeEdit();
        };

        const handleKeyDown = (event: KeyboardEvent) => {
            if (event.key === 'Escape') closeEdit();
        };

        updateOverlayRect();
        window.addEventListener('resize', updateOverlayRect);
        window.addEventListener('scroll', updateOverlayRect, true);
        document.addEventListener('pointerdown', handlePointerDown);
        document.addEventListener('keydown', handleKeyDown);

        return () => {
            window.removeEventListener('resize', updateOverlayRect);
            window.removeEventListener('scroll', updateOverlayRect, true);
            document.removeEventListener('pointerdown', handlePointerDown);
            document.removeEventListener('keydown', handleKeyDown);
        };
    }, [isEditOpen, isMobile, updateOverlayRect, closeEdit]);

    const shouldRenderDesktopEditPortal = !isMobile && (isEditOpen || overlayRect !== null);

    return (
        <article
            ref={cardRef}
            className={cn(
                'group relative rounded-2xl sm:rounded-3xl border border-border bg-card transition-colors',
                isMobile ? 'flex flex-col gap-2.5 p-3.5' : 'flex items-center gap-3 p-4',
                (isEditOpen || confirmDelete) && 'z-50'
            )}
        >
            {isMobile ? (
                <>
                    <div className="flex items-center gap-2.5">
                        <ModelAvatar size={36} />
                        <div className="min-w-0 flex-1">
                            <h3 className="truncate text-sm font-semibold text-card-foreground leading-tight">
                                {model.name}
                            </h3>
                        </div>
                        <div
                            className={cn(
                                'flex shrink-0 items-center gap-1.5',
                                confirmDelete && 'invisible pointer-events-none'
                            )}
                        >
                            <button
                                ref={editButtonRef}
                                type="button"
                                aria-label={t('card.edit')}
                                onClick={handleEditClick}
                                disabled={isEditOpen || confirmDelete}
                                className="flex size-8 items-center justify-center rounded-lg bg-muted/60 text-muted-foreground transition-colors hover:bg-muted disabled:opacity-50"
                                title={t('card.edit')}
                            >
                                <Pencil className="size-3.5" />
                            </button>
                            <button
                                type="button"
                                aria-label={t('card.delete')}
                                onClick={handleDeleteClick}
                                disabled={isEditOpen || confirmDelete}
                                className="flex size-8 items-center justify-center rounded-lg bg-destructive/10 text-destructive transition-colors hover:bg-destructive hover:text-destructive-foreground disabled:opacity-50"
                                title={t('card.delete')}
                            >
                                <Trash2 className="size-3.5" />
                            </button>
                        </div>
                    </div>

                    <div className="grid grid-cols-2 gap-1.5 text-xs tabular-nums">
                        <div className="rounded-xl bg-muted/45 px-2.5 py-1.5">
                            <div className="flex items-center gap-1 text-[11px] text-muted-foreground">
                                <ArrowDownToLine className="size-3 shrink-0" style={{ color: brandColor }} />
                                <span className="truncate">{t('overlay.input')}</span>
                            </div>
                            <div className="mt-0.5 font-semibold text-card-foreground">${model.input.toFixed(2)}</div>
                        </div>
                        <div className="rounded-xl bg-muted/45 px-2.5 py-1.5">
                            <div className="flex items-center gap-1 text-[11px] text-muted-foreground">
                                <ArrowDownToLine className="size-3 shrink-0 opacity-75" style={{ color: brandColor }} />
                                <span className="truncate">{t('overlay.cacheRead')}</span>
                            </div>
                            <div className="mt-0.5 font-semibold text-card-foreground">${model.cache_read.toFixed(2)}</div>
                        </div>
                        <div className="rounded-xl bg-muted/45 px-2.5 py-1.5">
                            <div className="flex items-center gap-1 text-[11px] text-muted-foreground">
                                <ArrowUpFromLine className="size-3 shrink-0" style={{ color: brandColor }} />
                                <span className="truncate">{t('overlay.output')}</span>
                            </div>
                            <div className="mt-0.5 font-semibold text-card-foreground">${model.output.toFixed(2)}</div>
                        </div>
                        <div className="rounded-xl bg-muted/45 px-2.5 py-1.5">
                            <div className="flex items-center gap-1 text-[11px] text-muted-foreground">
                                <ArrowUpFromLine className="size-3 shrink-0 opacity-75" style={{ color: brandColor }} />
                                <span className="truncate">{t('overlay.cacheWrite')}</span>
                            </div>
                            <div className="mt-0.5 font-semibold text-card-foreground">${model.cache_write.toFixed(2)}</div>
                        </div>
                    </div>
                </>
            ) : (
                <>
                    <ModelAvatar size={52} />

                    <div className="flex-1 min-w-0 flex flex-col justify-center gap-2">
                        <Tooltip side="top" sideOffset={10} align="start">
                            <TooltipTrigger className='text-base font-semibold text-card-foreground leading-tight truncate'>
                                {model.name}
                            </TooltipTrigger>
                            <TooltipContent key={model.name}>
                                {model.name}
                            </TooltipContent>
                        </Tooltip>

                        {isListLayout ? (
                            <p className="flex items-center gap-2 overflow-hidden text-sm text-muted-foreground whitespace-nowrap">
                                <span className="inline-flex items-center gap-1">
                                    <ArrowDownToLine className="size-3.5 shrink-0" style={{ color: brandColor }} />
                                    {t('card.inputCache')}
                                    <span className="tabular-nums">{model.input.toFixed(2)}/{model.cache_read.toFixed(2)}$</span>
                                </span>
                                <span className="text-muted-foreground/60">|</span>
                                <span className="inline-flex items-center gap-1 overflow-hidden">
                                    <ArrowUpFromLine className="size-3.5 shrink-0" style={{ color: brandColor }} />
                                    {t('card.outputCache')}
                                    <span className="tabular-nums truncate">{model.output.toFixed(2)}/{model.cache_write.toFixed(2)}$</span>
                                </span>
                            </p>
                        ) : (
                            <>
                                <p className="flex items-center gap-1.5 text-sm text-muted-foreground">
                                    <ArrowDownToLine className="size-3.5" style={{ color: brandColor }} />
                                    {t('card.inputCache')}
                                    <span className="tabular-nums">{model.input.toFixed(2)}/{model.cache_read.toFixed(2)}$</span>
                                </p>

                                <p className="flex items-center gap-1.5 text-sm text-muted-foreground">
                                    <ArrowUpFromLine className="size-3.5" style={{ color: brandColor }} />
                                    {t('card.outputCache')}
                                    <span className="tabular-nums">{model.output.toFixed(2)}/{model.cache_write.toFixed(2)}$</span>
                                </p>
                            </>
                        )}
                    </div>

                    <div
                        className={cn(
                            isListLayout
                                ? 'shrink-0 flex items-center gap-2 self-center'
                                : 'shrink-0 flex flex-col justify-between self-stretch',
                            (isEditOpen || confirmDelete) && 'invisible pointer-events-none'
                        )}
                    >
                        <motion.button
                            ref={editButtonRef}
                            layoutId={editLayoutId}
                            type="button"
                            aria-label={t('card.edit')}
                            onClick={handleEditClick}
                            disabled={isEditOpen || confirmDelete}
                            className="h-9 w-9 flex items-center justify-center rounded-lg bg-muted/60 text-muted-foreground transition-colors hover:bg-muted disabled:opacity-50"
                            title={t('card.edit')}
                        >
                            <Pencil className="size-4" />
                        </motion.button>

                        <motion.button
                            layoutId={deleteLayoutId}
                            type="button"
                            aria-label={t('card.delete')}
                            onClick={handleDeleteClick}
                            disabled={isEditOpen || confirmDelete}
                            className="h-9 w-9 flex items-center justify-center rounded-lg bg-destructive/10 text-destructive transition-colors hover:bg-destructive hover:text-destructive-foreground disabled:opacity-50"
                            title={t('card.delete')}
                        >
                            <Trash2 className="size-4" />
                        </motion.button>
                    </div>
                </>
            )}

            <AnimatePresence>
                {confirmDelete && (
                    <ModelDeleteOverlay
                        layoutId={isMobile ? undefined : deleteLayoutId}
                        isPending={deleteModel.isPending}
                        onCancel={handleCancelDelete}
                        onConfirm={handleConfirmDelete}
                    />
                )}
            </AnimatePresence>

            {isMobile && isEditOpen ? (
                <Dialog open={isEditOpen} onOpenChange={(open) => { if (!open) closeEdit(); }}>
                    <DialogContent className="w-[calc(100vw-1.5rem)] max-w-md max-h-[85dvh] overflow-y-auto overscroll-y-contain rounded-2xl p-4">
                        <DialogHeader className="text-left pr-6">
                            <DialogTitle className="truncate text-base font-semibold">
                                {model.name}
                            </DialogTitle>
                        </DialogHeader>
                        <ModelEditFormBody
                            brandColor={brandColor}
                            editValues={editValues}
                            isPending={updateModel.isPending}
                            onChange={setEditValues}
                            onCancel={handleCancelEdit}
                            onSave={handleSaveEdit}
                        />
                    </DialogContent>
                </Dialog>
            ) : null}

            {shouldRenderDesktopEditPortal && typeof document !== 'undefined'
                ? createPortal(
                    <AnimatePresence onExitComplete={() => setOverlayRect(null)}>
                        {isEditOpen && overlayRect && (
                            <div
                                ref={editOverlayRef}
                                className="fixed z-[90]"
                                style={{
                                    top: `${overlayRect.top}px`,
                                    left: `${overlayRect.left}px`,
                                    width: `${overlayRect.width}px`,
                                }}
                            >
                                <div className="relative">
                                    <ModelEditOverlay
                                        layoutId={editLayoutId}
                                        modelName={model.name}
                                        brandColor={brandColor}
                                        editValues={editValues}
                                        isPending={updateModel.isPending}
                                        onChange={setEditValues}
                                        onCancel={handleCancelEdit}
                                        onSave={handleSaveEdit}
                                    />
                                </div>
                            </div>
                        )}
                    </AnimatePresence>,
                    document.body
                )
                : null}
        </article>
    );
});
