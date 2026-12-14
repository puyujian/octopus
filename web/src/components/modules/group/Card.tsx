'use client';

import { memo, useDeferredValue, useState, useMemo, useCallback, useEffect, useRef } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { ChevronDown, ChevronUp, Trash2, X, Pencil, Pin, PinOff } from 'lucide-react';
import { motion, AnimatePresence } from 'motion/react';
import { type Group, useDeleteGroup, useUpdateGroup, useToggleGroupPin } from '@/api/endpoints/group';
import type { LLMChannel } from '@/api/endpoints/model';
import type { GroupHealthGroupView } from '@/api/endpoints/group-health';
import { useTranslations } from 'next-intl';
import { EASING } from '@/lib/animations/fluid-transitions';
import { cn } from '@/lib/utils';
import { toast } from '@/components/common/Toast';
import { CopyIconButton } from '@/components/common/CopyButton';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/animate-ui/components/animate/tooltip';
import { useIsMobile } from '@/hooks/use-mobile';
import type { SelectedMember } from './ItemList';
import { MemberList } from './ItemList';
import { GroupEditor, type GroupEditorValues } from './Editor';
import { GroupHealthBadge } from './health';
import { modelChannelKey, MODE_LABELS } from './utils';
import { GroupMode, type GroupUpdateRequest } from '@/api/endpoints/group';
import { PresetPopover } from './PresetPopover';
import {
    MorphingDialog,
    MorphingDialogClose,
    MorphingDialogContainer,
    MorphingDialogContent,
    MorphingDialogDescription,
    MorphingDialogTitle,
    MorphingDialogTrigger,
    useMorphingDialog,
} from '@/components/ui/morphing-dialog';

interface EditDialogContentProps {
    group: Group;
    displayMembers: SelectedMember[];
    isSubmitting: boolean;
    onSubmit: (values: GroupEditorValues, onDone?: () => void) => void;
}

function EditDialogContent({ group, displayMembers, isSubmitting, onSubmit }: EditDialogContentProps) {
    const { setIsOpen } = useMorphingDialog();
    const t = useTranslations('group');
    return (
        <>
            <MorphingDialogTitle className="shrink-0">
                <header className="mb-3 flex items-center justify-between">
                    <h2 className="text-2xl font-bold text-card-foreground">
                        {t('detail.actions.edit')}
                    </h2>
                    <MorphingDialogClose className="relative right-0 top-0" />
                </header>
            </MorphingDialogTitle>
            <MorphingDialogDescription className="flex-none overflow-visible flex flex-col md:flex-1 md:min-h-0 md:overflow-hidden">
                <GroupEditor
                    key={`edit-group-${group.id}`}
                    initial={{
                        name: group.name,
                        match_regex: group.match_regex ?? '',
                        param_override: group.param_override ?? '',
                        mode: group.mode,
                        first_token_time_out: group.first_token_time_out ?? 0,
                        session_keep_time: group.session_keep_time ?? 0,
                        retry_enabled: group.retry_enabled ?? false,
                        max_retries: group.max_retries ?? 3,
                        members: displayMembers,
                    }}
                    submitText={t('detail.actions.save')}
                    submittingText={t('create.submitting')}
                    isSubmitting={isSubmitting}
                    onCancel={() => setIsOpen(false)}
                    onSubmit={(v) => onSubmit(v, () => setIsOpen(false))}
                />
            </MorphingDialogDescription>
        </>
    );
}

interface GroupCardProps {
    group: Group;
    modelChannelByKey: ReadonlyMap<string, LLMChannel>;
    healthEnabled: boolean;
    healthView?: GroupHealthGroupView;
}

export const GroupCard = memo(function GroupCard({ group, modelChannelByKey, healthEnabled, healthView }: GroupCardProps) {
    const t = useTranslations('group');
    const isMobile = useIsMobile();
    const queryClient = useQueryClient();
    const updateGroup = useUpdateGroup();
    const deleteGroup = useDeleteGroup();
    const togglePin = useToggleGroupPin();

    // 先显示固定高度的卡片，拖拽列表在可中断的渲染中挂载。
    const showMemberList = useDeferredValue(true, false);
    const [confirmDelete, setConfirmDelete] = useState(false);
    const [mobileMembersExpanded, setMobileMembersExpanded] = useState(false);
    const [pendingOrder, setPendingOrder] = useState<SelectedMember[] | null>(null);
    const [weightOverrides, setWeightOverrides] = useState<Record<string, number>>({});
    const weightTimerRef = useRef<NodeJS.Timeout | null>(null);
    const queuedOrderRef = useRef<SelectedMember[] | null>(null);
    const reorderRequestRef = useRef<Promise<void> | null>(null);

    const displayMembers = useMemo((): SelectedMember[] =>
        [...(group.items || [])]
            .sort((a, b) => a.priority - b.priority)
            .map((item) => {
                const key = modelChannelKey(item.channel_id, item.model_name);
                const modelChannel = modelChannelByKey.get(key);
                return {
                    ...modelChannel,
                    id: key,
                    name: item.model_name,
                    enabled: modelChannel?.enabled ?? true,
                    channel_id: item.channel_id,
                    channel_name: modelChannel?.channel_name ?? `Channel ${item.channel_id}`,
                    item_id: item.id,
                    weight: item.weight,
                };
            }),
        [group.items, modelChannelByKey]
    );

    const renderedMembers = useMemo(
        () => (pendingOrder ?? displayMembers).map((member) => {
            const nextWeight = weightOverrides[member.id];
            return nextWeight === undefined ? member : { ...member, weight: nextWeight };
        }),
        [displayMembers, pendingOrder, weightOverrides]
    );

    useEffect(() => {
        return () => { if (weightTimerRef.current) clearTimeout(weightTimerRef.current); };
    }, []);

    const onSuccess = useCallback(() => toast.success(t('toast.updated')), [t]);
    const onError = useCallback((error: Error) => toast.error(t('toast.updateFailed'), { description: error.message }), [t]);

    // Avoid UI flicker: drag-reorder also uses the same mutation, so only "mode switch" should lock mode buttons.
    const isUpdatingMode = (() => {
        if (!updateGroup.isPending) return false;
        const v = updateGroup.variables;
        if (typeof v !== 'object' || v === null) return false;
        return 'mode' in v && typeof (v as { mode?: unknown }).mode === 'number';
    })();

    const getCurrentGroup = useCallback(
        () => queryClient.getQueryData<Group[]>(['groups', 'list'])?.find((g) => g.id === group.id),
        [group.id, queryClient],
    );

    const clearWeightOverride = useCallback((id: string) => {
        setWeightOverrides((prev) => {
            if (!(id in prev)) return prev;
            const next = { ...prev };
            delete next[id];
            return next;
        });
    }, []);

    const handleReorder = useCallback((nextMembers: SelectedMember[]) => {
        const groupId = group.id;
        if (!groupId || (updateGroup.isPending && !reorderRequestRef.current)) return;
        queuedOrderRef.current = nextMembers;
        setPendingOrder(nextMembers);
        if (reorderRequestRef.current) return;

        const saveOrder = async () => {
            // Save one order at a time and keep the most recent order from subsequent drops.
            while (queuedOrderRef.current) {
                const order = queuedOrderRef.current;
                queuedOrderRef.current = null;
                const priorities = new Map(getCurrentGroup()?.items?.map((item) => [item.id, item.priority]));
                const itemsToUpdate = order.flatMap((member, index) => {
                    const id = member.item_id;
                    const priority = index + 1;
                    const previous = priorities.get(id);
                    return id && previous !== undefined && previous !== priority
                        ? [{ id, priority, weight: member.weight ?? 1 }]
                        : [];
                });
                if (itemsToUpdate.length > 0) {
                    await updateGroup.mutateAsync({ id: groupId, items_to_update: itemsToUpdate });
                }
            }
        };
        reorderRequestRef.current = saveOrder().then(onSuccess, onError).then(() => {
            queuedOrderRef.current = null;
            reorderRequestRef.current = null;
            setPendingOrder(null);
        });
    }, [getCurrentGroup, group.id, updateGroup, onSuccess, onError]);

    const handleRemoveMember = useCallback((id: string) => {
        const member = renderedMembers.find((m) => m.id === id);
        clearWeightOverride(id);
        if (member?.item_id !== undefined) updateGroup.mutate({ id: group.id!, items_to_delete: [member.item_id] }, { onSuccess, onError });
    }, [clearWeightOverride, group.id, renderedMembers, updateGroup, onSuccess, onError]);

    const handleWeightChange = useCallback((id: string, weight: number) => {
        const itemId = renderedMembers.find((member) => member.id === id)?.item_id;
        if (!group.id || !itemId) return;
        setWeightOverrides((prev) => ({ ...prev, [id]: weight }));
        if (weightTimerRef.current) clearTimeout(weightTimerRef.current);
        weightTimerRef.current = setTimeout(async () => {
            // A weight update also writes priority, so use the order after the reorder settles.
            await reorderRequestRef.current;
            const item = getCurrentGroup()?.items?.find((item) => item.id === itemId);
            if (!item) return;
            updateGroup.mutate(
                { id: group.id!, items_to_update: [{ id: itemId, priority: item.priority, weight }] },
                {
                    onSuccess: () => {
                        clearWeightOverride(id);
                        onSuccess();
                    },
                    onError,
                }
            );
        }, 500);
    }, [clearWeightOverride, getCurrentGroup, group.id, renderedMembers, updateGroup, onSuccess, onError]);

    const handleSubmitEdit = useCallback((values: GroupEditorValues, onDone?: () => void) => {
        if (!group.id) return;

        const originalItems = [...(group.items || [])].sort((a, b) => a.priority - b.priority);
        const originalById = new Map<number, { priority: number; weight: number }>();
        const originalIds = new Set<number>();
        originalItems.forEach((it) => {
            if (typeof it.id === 'number') {
                originalIds.add(it.id);
                originalById.set(it.id, { priority: it.priority, weight: it.weight });
            }
        });

        const newIds = new Set<number>();
        values.members.forEach((m) => { if (typeof m.item_id === 'number') newIds.add(m.item_id); });

        const items_to_delete = Array.from(originalIds).filter((id) => !newIds.has(id));

        const items_to_add = values.members
            .map((m, idx) => ({ m, priority: idx + 1 }))
            .filter(({ m }) => typeof m.item_id !== 'number')
            .map(({ m, priority }) => ({
                channel_id: m.channel_id,
                model_name: m.name,
                priority,
                weight: m.weight ?? 1,
            }));

        const items_to_update = values.members
            .map((m, idx) => ({ m, priority: idx + 1 }))
            .filter(({ m }) => typeof m.item_id === 'number')
            .map(({ m, priority }) => {
                const id = m.item_id!;
                const orig = originalById.get(id);
                const weight = m.weight ?? 1;
                if (!orig) return null;
                if (orig.priority === priority && orig.weight === weight) return null;
                return { id, priority, weight };
            })
            .filter((x): x is { id: number; priority: number; weight: number } => x !== null);

        const payload: GroupUpdateRequest = { id: group.id };
        const nextName = values.name.trim();
        const nextRegex = (values.match_regex ?? '').trim();
        const nextParamOverride = (values.param_override ?? '').trim();
        const nextFirstTokenTimeOut = values.first_token_time_out ?? 0;
        const nextSessionKeepTime = values.session_keep_time ?? 0;

        if (nextName && nextName !== group.name) payload.name = nextName;
        if (values.mode !== group.mode) payload.mode = values.mode;
        if (nextRegex !== (group.match_regex ?? '')) payload.match_regex = nextRegex;
        if (nextParamOverride !== (group.param_override ?? '')) payload.param_override = nextParamOverride;
        if (nextFirstTokenTimeOut !== (group.first_token_time_out ?? 0)) payload.first_token_time_out = nextFirstTokenTimeOut;
        if (nextSessionKeepTime !== (group.session_keep_time ?? 0)) payload.session_keep_time = nextSessionKeepTime;
        if (values.retry_enabled !== (group.retry_enabled ?? false)) payload.retry_enabled = values.retry_enabled;
        if (values.max_retries !== (group.max_retries ?? 3)) payload.max_retries = values.max_retries;
        if (items_to_add.length) payload.items_to_add = items_to_add;
        if (items_to_update.length) payload.items_to_update = items_to_update;
        if (items_to_delete.length) payload.items_to_delete = items_to_delete;

        if (Object.keys(payload).length === 1) {
            onDone?.();
            return;
        }

        updateGroup.mutate(payload, {
            onSuccess: () => {
                onSuccess();
                onDone?.();
            },
            onError,
        });
    }, [group.first_token_time_out, group.session_keep_time, group.retry_enabled, group.max_retries, group.param_override, group.id, group.items, group.match_regex, group.mode, group.name, onSuccess, onError, updateGroup]);

    const handleTogglePin = useCallback(() => {
        if (!group.id || togglePin.isPending) return;
        togglePin.mutate(
            { groupID: group.id, pinned: !group.pinned },
            {
                onSuccess: () => toast.success(group.pinned ? t('toast.unpinned') : t('toast.pinned')),
                onError: (e) => toast.error(t('toast.pinFailed'), { description: e.message }),
            },
        );
    }, [group.id, group.pinned, togglePin, t]);

    const handleConfirmDelete = useCallback(() => {
        if (!group.id) return;
        deleteGroup.mutate(group.id, {
            onSuccess: () => toast.success(t('toast.deleted')),
            onError: (e) => toast.error(t('toast.deleteFailed'), { description: e.message }),
        });
    }, [deleteGroup, group.id, t]);

    return (
        <article className="relative group/card flex flex-col rounded-2xl sm:rounded-3xl border border-border bg-card text-card-foreground p-3.5 sm:p-4 shadow-sm">
            <header className="flex items-center justify-between mb-2.5 sm:mb-3 relative overflow-visible rounded-xl -mx-1 px-1 -my-1 py-1">
                <div className="relative flex-1 mr-2 min-w-0 group/title flex items-center gap-1.5">
                    {group.pinned ? (
                        <Pin className="size-3.5 shrink-0 text-primary fill-current md:hidden" aria-hidden="true" />
                    ) : null}
                    <Tooltip side="top" sideOffset={10} align="center">
                        <TooltipTrigger asChild>
                            <h3 className="text-base sm:text-lg font-bold truncate">{group.name}</h3>
                        </TooltipTrigger>
                        <TooltipContent key={group.name}>{group.name}</TooltipContent>
                    </Tooltip>
                </div>

                <div className="flex items-center gap-0.5 sm:gap-1 shrink-0">
                    <button
                        type="button"
                        disabled={togglePin.isPending || !group.id}
                        aria-label={group.pinned ? t('pin.unpin') : t('pin.pin')}
                        title={group.pinned ? t('pin.unpin') : t('pin.pin')}
                        onClick={handleTogglePin}
                        className={cn(
                            'md:hidden p-1.5 rounded-lg transition-colors hover:bg-muted disabled:opacity-50 disabled:pointer-events-none',
                            group.pinned ? 'text-primary' : 'text-muted-foreground hover:text-foreground',
                        )}
                    >
                        {group.pinned ? <Pin className="size-4 fill-current" /> : <PinOff className="size-4" />}
                    </button>

                    <Tooltip side="top" sideOffset={10} align="center">
                        <TooltipTrigger>
                            <CopyIconButton
                                text={group.name}
                                className="p-1.5 rounded-lg transition-colors hover:bg-muted text-muted-foreground hover:text-foreground"
                                copyIconClassName="size-4"
                                checkIconClassName="size-4 text-primary"
                            />
                        </TooltipTrigger>
                        <TooltipContent>{t('detail.actions.copyName')}</TooltipContent>
                    </Tooltip>

                    <PresetPopover group={group} />

                    <MorphingDialog>
                        <MorphingDialogTrigger
                            aria-label={t('detail.actions.edit')}
                            className="p-1.5 rounded-lg transition-colors hover:bg-muted text-muted-foreground hover:text-foreground"
                        >
                            <Tooltip side="top" sideOffset={10} align="center">
                                <TooltipTrigger asChild>
                                    <Pencil className="size-4" />
                                </TooltipTrigger>
                                <TooltipContent>{t('detail.actions.edit')}</TooltipContent>
                            </Tooltip>
                        </MorphingDialogTrigger>

                        <MorphingDialogContainer>
                            <MorphingDialogContent className="relative w-[calc(100vw-1rem)] sm:w-screen max-w-full md:max-w-4xl bg-card text-card-foreground px-4 py-3 sm:px-6 sm:py-4 rounded-2xl sm:rounded-3xl h-auto max-h-[calc(100dvh-1rem)] overflow-y-auto overscroll-contain md:h-[calc(100vh-2rem)] md:max-h-none md:overflow-hidden flex flex-col">
                                <EditDialogContent
                                    group={group}
                                    displayMembers={displayMembers}
                                    isSubmitting={updateGroup.isPending}
                                    onSubmit={handleSubmitEdit}
                                />
                            </MorphingDialogContent>
                        </MorphingDialogContainer>
                    </MorphingDialog>

                    <button
                        type="button"
                        aria-label={t('detail.actions.delete')}
                        title={t('detail.actions.delete')}
                        onClick={() => setConfirmDelete((prev) => !prev)}
                        className="md:hidden p-1.5 rounded-lg hover:bg-destructive/10 text-muted-foreground hover:text-destructive transition-colors"
                    >
                        <Trash2 className="size-4" />
                    </button>
                </div>
            </header>

            {isMobile && confirmDelete && (
                <div className="mb-2.5 flex items-center justify-between gap-2 rounded-xl bg-destructive px-2.5 py-2 text-destructive-foreground">
                    <button
                        type="button"
                        aria-label="Cancel"
                        onClick={() => setConfirmDelete(false)}
                        className="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg bg-destructive-foreground/20 text-destructive-foreground transition-all hover:bg-destructive-foreground/30 active:scale-95"
                    >
                        <X className="size-4" />
                    </button>
                    <button
                        type="button"
                        onClick={handleConfirmDelete}
                        disabled={deleteGroup.isPending}
                        className="h-7 flex-1 flex items-center justify-center gap-1.5 rounded-lg bg-destructive-foreground px-3 text-destructive text-xs font-semibold transition-all hover:bg-destructive-foreground/90 active:scale-[0.98] disabled:opacity-50 disabled:cursor-not-allowed"
                    >
                        <Trash2 className="size-3.5" />
                        {t('detail.actions.confirmDelete')}
                    </button>
                </div>
            )}

            {/* Mode: quick switch (no need to enter Edit) */}
            <div className="flex gap-1 mb-2.5 sm:mb-3">
                {([GroupMode.RoundRobin, GroupMode.Random, GroupMode.Failover, GroupMode.Weighted] as const).map((m) => (
                    <button
                        key={m}
                        type="button"
                        aria-disabled={isUpdatingMode || !group.id}
                        onClick={() => {
                            if (isUpdatingMode || !group.id) return;
                            if (m === group.mode) return;
                            updateGroup.mutate({ id: group.id!, mode: m }, { onSuccess, onError });
                        }}
                        className={cn(
                            'flex-1 py-1.5 sm:py-1 text-xs rounded-lg transition-colors',
                            group.mode === m ? 'bg-primary text-primary-foreground' : 'bg-muted hover:bg-muted/80',
                            // Keep visuals stable (no opacity/disabled flicker) while still preventing double-submit via onClick guard.
                            (!group.id) && 'cursor-not-allowed opacity-50'
                        )}
                    >
                        {t(`mode.${MODE_LABELS[m]}`)}
                    </button>
                ))}
            </div>

            {healthEnabled && group.id ? <GroupHealthBadge group={group} view={healthView} /> : null}

            {isMobile ? (
                <section
                    className={cn(
                        'rounded-xl border border-border/50 overflow-hidden relative transition-colors duration-150',
                        mobileMembersExpanded ? 'bg-muted/30' : 'bg-muted/25',
                    )}
                >
                    <motion.div
                        key={mobileMembersExpanded ? 'members-expanded' : 'members-collapsed'}
                        initial={{ opacity: 0, y: 4 }}
                        animate={{ opacity: 1, y: 0 }}
                        transition={{ duration: 0.18, ease: EASING.easeOutExpo }}
                    >
                        {mobileMembersExpanded ? (
                            <>
                                <div className="flex items-center justify-between border-b border-border/50 bg-card/70 px-3 py-1.5 text-xs">
                                    <span className="font-medium text-muted-foreground tabular-nums">
                                        {renderedMembers.length}
                                    </span>
                                    <button
                                        type="button"
                                        aria-expanded={true}
                                        aria-label={t('card.collapseMembers')}
                                        onClick={() => setMobileMembersExpanded(false)}
                                        className="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 font-medium text-primary hover:bg-primary/10 transition-[background-color,transform] duration-150 active:scale-95"
                                    >
                                        <span>{t('card.collapseMembers')}</span>
                                        <ChevronUp className="size-3.5" />
                                    </button>
                                </div>
                                <div className="h-72 relative">
                                    <MemberList
                                        members={renderedMembers}
                                        onReorder={handleReorder}
                                        onRemove={handleRemoveMember}
                                        onWeightChange={handleWeightChange}
                                        autoScrollOnAdd={false}
                                        showWeight={group.mode === GroupMode.Weighted}
                                        reorderDisabled={updateGroup.isPending && !pendingOrder}
                                        chainTouchScroll
                                    />
                                </div>
                            </>
                        ) : (
                            <>
                                {renderedMembers.length === 0 ? (
                                    <div className="px-3 py-3 text-center text-xs text-muted-foreground">
                                        {t('card.empty')}
                                    </div>
                                ) : (
                                    <div className="divide-y divide-border/40">
                                        {renderedMembers.slice(0, 3).map((member, index) => (
                                            <div
                                                key={member.id}
                                                className={cn(
                                                    'flex items-center gap-2 px-2.5 py-1.5 text-xs',
                                                    !member.enabled && 'opacity-55',
                                                )}
                                            >
                                                <span className="w-4 shrink-0 text-[10px] font-medium tabular-nums text-muted-foreground">
                                                    {index + 1}
                                                </span>
                                                <span className="min-w-0 flex-1 truncate font-medium text-foreground">
                                                    {member.name}
                                                </span>
                                                <span className="max-w-[7rem] shrink-0 truncate rounded-md bg-background/80 px-1.5 py-0.5 text-[10px] text-muted-foreground">
                                                    {member.channel_name}
                                                </span>
                                                {group.mode === GroupMode.Weighted && (
                                                    <span className="shrink-0 text-[10px] font-medium tabular-nums text-primary">
                                                        ×{member.weight ?? 1}
                                                    </span>
                                                )}
                                            </div>
                                        ))}
                                    </div>
                                )}
                                {renderedMembers.length > 0 && (
                                    <button
                                        type="button"
                                        aria-expanded={false}
                                        aria-label={t('card.expandMembers')}
                                        onClick={() => setMobileMembersExpanded(true)}
                                        className="flex w-full items-center justify-center gap-1 border-t border-border/50 bg-card/60 py-1.5 text-xs font-medium text-muted-foreground transition-[color,transform] duration-150 hover:text-foreground active:scale-[0.98]"
                                    >
                                        <ChevronDown className="size-3.5" />
                                        <span>{t('card.expandMembers')}</span>
                                        <span className="tabular-nums">({renderedMembers.length})</span>
                                    </button>
                                )}
                            </>
                        )}
                    </motion.div>
                </section>
            ) : (
                <section className="rounded-xl border border-border/50 bg-muted/30 overflow-hidden relative h-101">
                    {showMemberList && (
                        <MemberList
                            members={renderedMembers}
                            onReorder={handleReorder}
                            onRemove={handleRemoveMember}
                            onWeightChange={handleWeightChange}
                            autoScrollOnAdd={false}
                            showWeight={group.mode === GroupMode.Weighted}
                            reorderDisabled={updateGroup.isPending && !pendingOrder}
                            chainTouchScroll
                        />
                    )}
                </section>
            )}

            {/* Floating secondary actions: desktop only (mobile actions are exposed in card header) */}
            {!isMobile && !confirmDelete && (
                <div
                    className={cn(
                        'hidden md:flex absolute left-3 bottom-3 z-10 items-center gap-0.5 rounded-xl bg-card/95 backdrop-blur-sm border border-border/40 shadow-sm p-0.5 transition-opacity duration-200',
                        'opacity-0 pointer-events-none group-hover/card:opacity-100 group-hover/card:pointer-events-auto group-focus-within/card:opacity-100 group-focus-within/card:pointer-events-auto',
                    )}
                >
                    <Tooltip side="top" sideOffset={6} align="center">
                        <TooltipTrigger asChild>
                            <button
                                type="button"
                                aria-label={group.pinned ? t('pin.unpin') : t('pin.pin')}
                                disabled={togglePin.isPending || !group.id}
                                onClick={handleTogglePin}
                                className={cn(
                                    'p-1.5 rounded-lg transition-colors hover:bg-muted disabled:opacity-50 disabled:pointer-events-none',
                                    group.pinned ? 'text-primary' : 'text-muted-foreground hover:text-foreground',
                                )}
                            >
                                {group.pinned ? <Pin className="size-4 fill-current" /> : <PinOff className="size-4" />}
                            </button>
                        </TooltipTrigger>
                        <TooltipContent>{group.pinned ? t('pin.unpin') : t('pin.pin')}</TooltipContent>
                    </Tooltip>

                    <Tooltip side="top" sideOffset={6} align="center">
                        <TooltipTrigger asChild>
                            <motion.button
                                layoutId={`delete-btn-group-${group.id}`}
                                type="button"
                                aria-label={t('detail.actions.delete')}
                                onClick={() => setConfirmDelete(true)}
                                className="p-1.5 rounded-lg hover:bg-destructive/10 text-muted-foreground hover:text-destructive transition-colors"
                            >
                                <Trash2 className="size-4" />
                            </motion.button>
                        </TooltipTrigger>
                        <TooltipContent>{t('detail.actions.delete')}</TooltipContent>
                    </Tooltip>
                </div>
            )}

            {!isMobile && (
                <AnimatePresence>
                    {confirmDelete && (
                        <motion.div
                            layoutId={`delete-btn-group-${group.id}`}
                            className="absolute left-3 bottom-3 z-10 flex items-center gap-2 bg-destructive p-2 rounded-xl shadow-md"
                            transition={{ type: 'spring', stiffness: 400, damping: 30 }}
                        >
                            <button
                                type="button"
                                aria-label="Cancel"
                                onClick={() => setConfirmDelete(false)}
                                className="flex h-7 w-7 items-center justify-center rounded-lg bg-destructive-foreground/20 text-destructive-foreground transition-all hover:bg-destructive-foreground/30 active:scale-95"
                            >
                                <X className="size-4" />
                            </button>
                            <button
                                type="button"
                                onClick={handleConfirmDelete}
                                disabled={deleteGroup.isPending}
                                className="h-7 px-3 flex items-center justify-center gap-2 rounded-lg bg-destructive-foreground text-destructive text-sm font-semibold transition-all hover:bg-destructive-foreground/90 active:scale-[0.98] disabled:opacity-50 disabled:cursor-not-allowed"
                            >
                                <Trash2 className="size-3.5" />
                                {t('detail.actions.confirmDelete')}
                            </button>
                        </motion.div>
                    )}
                </AnimatePresence>
            )}
        </article >
    );
});
