'use client';

import { useEffect, useId, useRef, useState, type TouchEvent } from 'react';
import { createPortal } from 'react-dom';
import { ChevronDown, ChevronsDown, ChevronsUp, ChevronUp, Layers, GripVertical, X, Trash2 } from 'lucide-react';
import {
    closestCenter,
    DndContext,
    DragOverlay,
    getScrollableAncestors,
    KeyboardSensor,
    PointerSensor,
    useSensor,
    useSensors,
    type DragEndEvent,
    type Modifier,
} from '@dnd-kit/core';
import {
    arrayMove,
    SortableContext,
    sortableKeyboardCoordinates,
    useSortable,
    verticalListSortingStrategy,
} from '@dnd-kit/sortable';
import { cn } from '@/lib/utils';
import { getModelIcon } from '@/lib/model-icons';
import type { LLMChannel } from '@/api/endpoints/model';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/animate-ui/components/animate/tooltip';
import { useTranslations } from 'next-intl';

export interface SelectedMember extends LLMChannel {
    id: string;
    item_id?: number;
    weight?: number;
}

interface TouchScrollGesture {
    parent: Element;
    parentTop: number;
    listTop: number;
    maxListTop: number;
    clientY: number;
    listScrolled: boolean;
}

const restrictToVertical: Modifier = ({ transform }) => ({ ...transform, x: 0 });

const memberRowClass = 'relative flex min-w-0 items-center gap-1.5 overflow-hidden rounded-lg border border-border/50 bg-background px-1.5 py-0.5 select-none md:gap-2 md:px-2.5 md:py-2';
const gripClass = 'flex min-h-11 min-w-11 shrink-0 items-center justify-center gap-0.5 rounded-md px-0.5 text-muted-foreground md:min-h-6 md:min-w-0 pointer-coarse:min-h-11 pointer-coarse:min-w-11';

function MemberGrip({ position, disabled }: { position: number; disabled: boolean }) {
    return (
        <>
            <GripVertical className="size-4 shrink-0" aria-hidden="true" />
            <span className={cn(
                'grid h-5 min-w-5 place-items-center rounded-md px-0.5 text-xs font-bold tabular-nums',
                disabled ? 'bg-muted text-muted-foreground' : 'bg-primary/10 text-primary'
            )}>
                {position}
            </span>
        </>
    );
}

function MemberInfo({ member, withTooltip }: { member: SelectedMember; withTooltip?: boolean }) {
    const { Avatar: ModelAvatar } = getModelIcon(member.name);
    const sourceLabel = [member.channel_name, member.site_id == null ? member.endpoint_type?.trim() : null]
        .filter(Boolean)
        .join(' · ');
    const nameClass = 'truncate text-sm font-medium leading-tight';

    return (
        <>
            <span className="shrink-0 max-[359px]:hidden">
                <ModelAvatar size={18} />
            </span>
            <div className="flex min-w-0 flex-1 flex-col">
                {withTooltip ? (
                    <Tooltip side="top" sideOffset={10} align="start">
                        <TooltipTrigger className={nameClass}>{member.name}</TooltipTrigger>
                        <TooltipContent key={member.name}>{member.name}</TooltipContent>
                    </Tooltip>
                ) : (
                    <span className={nameClass}>{member.name}</span>
                )}
                <span className="truncate text-[10px] leading-tight text-muted-foreground">{sourceLabel}</span>
            </div>
        </>
    );
}

function MemberItem({
    member,
    onRemove,
    onWeightChange,
    isRemoving,
    index,
    sortingDisabled,
    showWeight = false,
    showConfirmDelete = true,
    onMove,
    canMoveUp = false,
    canMoveDown = false,
    moveToEnds,
}: {
    member: SelectedMember;
    onRemove: (id: string) => void;
    onWeightChange?: (id: string, weight: number) => void;
    isRemoving: boolean;
    index: number;
    sortingDisabled: boolean;
    showWeight?: boolean;
    showConfirmDelete?: boolean;
    onMove?: (from: number, to: number) => void;
    canMoveUp?: boolean;
    canMoveDown?: boolean;
    moveToEnds?: { first: number; last: number };
}) {
    const t = useTranslations('group');
    const [confirmDelete, setConfirmDelete] = useState(false);
    const isDisabled = member.enabled === false;
    const canDrag = !sortingDisabled && !isRemoving && !confirmDelete;
    const { attributes, listeners, setNodeRef, setActivatorNodeRef, transform, transition, isDragging } = useSortable({
        id: member.id,
        disabled: { draggable: !canDrag, droppable: isRemoving },
    });
    const dragLabel = t('form.dragItem', { name: member.name });

    return (
        <div
            ref={setNodeRef}
            className={cn('rounded-lg motion-reduce:transition-none!', isDragging && 'bg-primary/10')}
            style={{ transform: transform ? `translate3d(0, ${transform.y}px, 0)` : undefined, transition }}
        >
            <div className={cn('grid transition-[grid-template-rows] duration-200 motion-reduce:transition-none', isRemoving ? 'grid-rows-[0fr]' : 'grid-rows-[1fr]')}>
                <div className={cn(
                    memberRowClass,
                    'min-h-0',
                    isDisabled && 'text-muted-foreground opacity-60 grayscale',
                    isRemoving && 'opacity-0 transition-opacity duration-200',
                    isDragging && 'pointer-events-none opacity-0',
                )}>
                    <button
                        type="button"
                        ref={setActivatorNodeRef}
                        {...attributes}
                        {...listeners}
                        aria-label={dragLabel}
                        title={dragLabel}
                        disabled={!canDrag}
                        className={cn(
                            gripClass,
                            'touch-none cursor-grab [-webkit-touch-callout:none] focus-visible:outline-2 focus-visible:outline-primary active:cursor-grabbing active:bg-primary/15 hover:bg-muted disabled:touch-auto disabled:cursor-default disabled:hover:bg-transparent',
                        )}
                    >
                        <MemberGrip position={index + 1} disabled={isDisabled} />
                    </button>
                    <MemberInfo member={member} withTooltip />

                    {showWeight && (
                        <input
                            type="number"
                            min={1}
                            value={member.weight ?? 1}
                            onChange={(e) => onWeightChange?.(member.id, Math.max(1, parseInt(e.target.value) || 1))}
                            className="h-7 w-9 shrink-0 rounded border border-border bg-muted/50 text-center text-xs focus:outline-none focus:ring-1 focus:ring-primary md:h-6 md:w-12"
                        />
                    )}

                    {onMove && (
                        <div className="flex shrink-0 items-center gap-0.5 md:hidden pointer-coarse:flex">
                            <button
                                type="button"
                                onClick={() => onMove(index, index - 1)}
                                disabled={!canDrag || !canMoveUp}
                                aria-label={t('form.moveUp')}
                                className="grid h-9 w-7 place-items-center rounded-md text-muted-foreground transition-colors hover:bg-muted hover:text-foreground disabled:opacity-25"
                            >
                                <ChevronUp className="size-4" />
                            </button>
                            <button
                                type="button"
                                onClick={() => onMove(index, index + 1)}
                                disabled={!canDrag || !canMoveDown}
                                aria-label={t('form.moveDown')}
                                className="grid h-9 w-7 place-items-center rounded-md text-muted-foreground transition-colors hover:bg-muted hover:text-foreground disabled:opacity-25"
                            >
                                <ChevronDown className="size-4" />
                            </button>
                        </div>
                    )}

                    {onMove && moveToEnds && (
                        <div className="flex shrink-0 items-center gap-0.5">
                            <button
                                type="button"
                                onClick={() => onMove(index, moveToEnds.first)}
                                disabled={!canDrag || index === moveToEnds.first}
                                aria-label={t('form.moveToTop', { name: member.name })}
                                title={t('form.moveToTop', { name: member.name })}
                                className="grid h-9 w-7 place-items-center rounded-md text-muted-foreground transition-colors hover:bg-muted hover:text-foreground disabled:opacity-25"
                            >
                                <ChevronsUp className="size-4" />
                            </button>
                            <button
                                type="button"
                                onClick={() => onMove(index, moveToEnds.last)}
                                disabled={!canDrag || index === moveToEnds.last}
                                aria-label={t('form.moveToBottom', { name: member.name })}
                                title={t('form.moveToBottom', { name: member.name })}
                                className="grid h-9 w-7 place-items-center rounded-md text-muted-foreground transition-colors hover:bg-muted hover:text-foreground disabled:opacity-25"
                            >
                                <ChevronsDown className="size-4" />
                            </button>
                        </div>
                    )}

                    {showConfirmDelete && confirmDelete ? (
                        <div className="absolute inset-0 flex items-center justify-center gap-2 rounded-lg bg-destructive p-1.5">
                            <button
                                type="button"
                                onClick={() => setConfirmDelete(false)}
                                className="flex size-6 items-center justify-center rounded-md bg-destructive-foreground/20 text-destructive-foreground transition-all hover:bg-destructive-foreground/30 active:scale-95"
                            >
                                <X className="size-3" />
                            </button>
                            <button
                                type="button"
                                onClick={() => onRemove(member.id)}
                                className="flex h-6 flex-1 items-center justify-center gap-1.5 rounded-md bg-destructive-foreground text-xs font-semibold text-destructive transition-all hover:bg-destructive-foreground/90 active:scale-[0.98]"
                            >
                                <Trash2 className="size-3" />
                            </button>
                        </div>
                    ) : (
                        <button
                            type="button"
                            onClick={() => showConfirmDelete ? setConfirmDelete(true) : onRemove(member.id)}
                            className="grid size-7 shrink-0 place-items-center rounded transition-colors hover:bg-destructive/10 hover:text-destructive md:size-5"
                        >
                            <X className="size-3" />
                        </button>
                    )}
                </div>
            </div>
        </div>
    );
}

export interface MemberListProps {
    members: SelectedMember[];
    onReorder: (members: SelectedMember[]) => void;
    onRemove: (id: string) => void;
    onWeightChange?: (id: string, weight: number) => void;
    /**
     * When true, auto-scroll the list to bottom when a *new visible* member appears
     * (i.e. a new member id is added). Useful in "editor" flows. Defaults to true.
     */
    autoScrollOnAdd?: boolean;
    removingIds?: Set<string>;
    showWeight?: boolean;
    /**
     * When true, show a confirmation overlay before removing an item.
     * When false, clicking the delete button removes the item immediately.
     * Defaults to true.
     */
    showConfirmDelete?: boolean;
    reorderDisabled?: boolean;
    chainTouchScroll?: boolean;
    showMoveToEnds?: boolean;
}

export function MemberList({
    members,
    onReorder,
    onRemove,
    onWeightChange,
    autoScrollOnAdd = true,
    removingIds,
    showWeight = false,
    showConfirmDelete = true,
    reorderDisabled = false,
    chainTouchScroll = false,
    showMoveToEnds = false,
}: MemberListProps) {
    const listId = useId();
    const scrollContainerRef = useRef<HTMLDivElement | null>(null);
    const prevMemberCountRef = useRef<number>(0);
    const hasMountedRef = useRef(false);
    const touchScrollRef = useRef<TouchScrollGesture | null>(null);
    const [activeId, setActiveId] = useState<string | number | null>(null);
    const sensors = useSensors(
        useSensor(PointerSensor, { activationConstraint: { distance: 6 } }),
        useSensor(KeyboardSensor, { coordinateGetter: sortableKeyboardCoordinates, scrollBehavior: 'auto' }),
    );

    const visibleCount = members.length - (removingIds?.size ?? 0);
    const isEmpty = visibleCount === 0;
    const sortingDisabled = reorderDisabled || visibleCount < 2;
    const moveToEnds = showMoveToEnds && !sortingDisabled ? {
        first: members.findIndex((member) => !removingIds?.has(member.id)),
        last: members.findLastIndex((member) => !removingIds?.has(member.id)),
    } : undefined;
    const memberIds = members.map((member) => member.id);
    const activeIndex = members.findIndex((member) => member.id === activeId);
    const activeMember = members[activeIndex];
    const t = useTranslations('group');

    useEffect(() => {
        // Skip the initial mount so we don't auto-scroll on first render / initial data load.
        if (!hasMountedRef.current) {
            hasMountedRef.current = true;
            prevMemberCountRef.current = members.length;
            return;
        }

        if (!autoScrollOnAdd) {
            prevMemberCountRef.current = members.length;
            return;
        }

        const hasNewMember = members.length > prevMemberCountRef.current;

        // Auto-scroll only when member count increases (i.e. added; not reorder / not "unhide").
        if (hasNewMember) {
            // Wait a tick for DOM/placeholder/layout to settle.
            requestAnimationFrame(() => {
                const el = scrollContainerRef.current;
                if (!el) return;
                el.scrollTo({ top: el.scrollHeight, behavior: 'smooth' });
            });
        }

        prevMemberCountRef.current = members.length;
    }, [members.length, autoScrollOnAdd]);

    const handleMove = (from: number, to: number) => {
        if (sortingDisabled || from === to || !members[from] || !members[to]) return;
        if (removingIds?.has(members[from].id) || removingIds?.has(members[to].id)) return;
        onReorder(arrayMove(members, from, to));
    };

    const handleDragEnd = ({ active, over }: DragEndEvent) => {
        setActiveId(null);
        if (!over) return;
        handleMove(
            members.findIndex((member) => member.id === active.id),
            members.findIndex((member) => member.id === over.id),
        );
    };

    const clearTouchScroll = () => {
        touchScrollRef.current = null;
    };

    const handleTouchStart = (event: TouchEvent<HTMLDivElement>) => {
        clearTouchScroll();
        if (event.touches.length !== 1 || activeId !== null) return;

        const list = event.currentTarget;
        const maxListTop = list.scrollHeight - list.clientHeight;
        if (maxListTop <= 0) return;

        const [parent] = getScrollableAncestors(list, 1);
        if (!parent) return;
        touchScrollRef.current = {
            parent,
            parentTop: parent.scrollTop,
            listTop: Math.max(0, Math.min(list.scrollTop, maxListTop)),
            maxListTop,
            clientY: event.touches[0].clientY,
            listScrolled: false,
        };
    };

    const handleTouchMove = (event: TouchEvent<HTMLDivElement>) => {
        const gesture = touchScrollRef.current;
        if (!gesture) return;
        // Leave the gesture to the browser when it already scrolls the parent.
        if (event.touches.length !== 1 || gesture.parent.scrollTop !== gesture.parentTop) {
            clearTouchScroll();
            return;
        }

        const clientY = event.touches[0].clientY;
        const listTop = Math.max(0, Math.min(event.currentTarget.scrollTop, gesture.maxListTop));
        const delta = gesture.clientY - clientY;
        const listDelta = listTop - gesture.listTop;
        gesture.clientY = clientY;
        gesture.listTop = listTop;
        gesture.listScrolled ||= listDelta !== 0;

        // Browsers may latch a swipe to the inner list even after it reaches an edge.
        if (!gesture.listScrolled || delta === 0) return;
        const atEdge = delta > 0 ? listTop >= gesture.maxListTop - 1 : listTop <= 1;
        if (!atEdge) return;

        const direction = Math.sign(delta);
        const remaining = Math.abs(delta) - Math.max(0, direction * listDelta);
        if (remaining <= 0) return;
        gesture.parent.scrollTop += direction * remaining;
        gesture.parentTop = gesture.parent.scrollTop;
    };

    return (
        <div className="relative h-full min-h-0">
            <div
                className={cn(
                    'absolute inset-0 flex flex-col items-center justify-center gap-2 text-muted-foreground',
                    'transition-opacity duration-200 ease-out',
                    isEmpty ? 'opacity-100' : 'opacity-0 pointer-events-none'
                )}
            >
                <Layers className="size-10 opacity-40" />
                <span className="text-sm">{t('card.empty')}</span>
            </div>

            <div
                className={cn(
                    'h-full overflow-y-auto transition-opacity duration-200 [overflow-anchor:none] md:pointer-fine:overscroll-contain',
                    isEmpty ? 'opacity-0' : 'opacity-100'
                )}
                ref={scrollContainerRef}
                onTouchStart={chainTouchScroll ? handleTouchStart : undefined}
                onTouchMove={chainTouchScroll ? handleTouchMove : undefined}
                onTouchEnd={chainTouchScroll ? clearTouchScroll : undefined}
                onTouchCancel={chainTouchScroll ? clearTouchScroll : undefined}
                onKeyDown={(event) => {
                    if (activeId !== null && event.key === 'Escape') event.preventDefault();
                }}
            >
                <DndContext
                    id={listId}
                    sensors={sensors}
                    collisionDetection={closestCenter}
                    modifiers={[restrictToVertical]}
                    autoScroll={{
                        canScroll: (element) => element === scrollContainerRef.current,
                        threshold: { x: 0, y: 0.15 },
                        acceleration: 6,
                        interval: 8,
                    }}
                    accessibility={{
                        screenReaderInstructions: { draggable: t('form.dragInstructions') },
                        announcements: {
                            onDragStart: () => t('form.dragStarted'),
                            onDragOver: ({ over }) => over ? t('form.dragPosition', {
                                position: members.findIndex((member) => member.id === over.id) + 1,
                            }) : undefined,
                            onDragEnd: ({ over }) => over ? t('form.dragFinished', {
                                position: members.findIndex((member) => member.id === over.id) + 1,
                            }) : undefined,
                            onDragCancel: () => t('form.dragCancelled'),
                        },
                    }}
                    onDragStart={({ active }) => {
                        clearTouchScroll();
                        setActiveId(active.id);
                    }}
                    onDragCancel={() => setActiveId(null)}
                    onDragEnd={handleDragEnd}
                >
                    <SortableContext items={memberIds} strategy={verticalListSortingStrategy}>
                        <div className="flex flex-col gap-1.5 p-2">
                            {members.map((member, index) => (
                                <MemberItem
                                    key={member.id}
                                    member={member}
                                    onRemove={onRemove}
                                    onWeightChange={onWeightChange}
                                    isRemoving={removingIds?.has(member.id) ?? false}
                                    index={index}
                                    sortingDisabled={sortingDisabled}
                                    showWeight={showWeight}
                                    showConfirmDelete={showConfirmDelete}
                                    onMove={visibleCount > 1 ? handleMove : undefined}
                                    canMoveUp={index > 0 && !removingIds?.has(members[index - 1].id)}
                                    canMoveDown={index < members.length - 1 && !removingIds?.has(members[index + 1].id)}
                                    moveToEnds={moveToEnds}
                                />
                            ))}
                        </div>
                    </SortableContext>
                    {activeMember && createPortal(
                        <DragOverlay dropAnimation={null} className="pointer-events-none" zIndex={60}>
                            <div aria-hidden="true" className={cn(memberRowClass, 'shadow-lg ring-2 ring-primary/40')}>
                                <span className={gripClass}>
                                    <MemberGrip position={activeIndex + 1} disabled={activeMember.enabled === false} />
                                </span>
                                <MemberInfo member={activeMember} />
                            </div>
                        </DragOverlay>,
                        document.body,
                    )}
                </DndContext>
            </div>
        </div>
    );
}
