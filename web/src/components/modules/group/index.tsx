'use client';

import { useCallback, useDeferredValue, useMemo } from 'react';
import { AlertCircle, FolderTree } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { GroupCard } from './Card';
import { memberKey } from './utils';
import { useModelChannelList } from '@/api/endpoints/model';
import { useGroupHealthList } from '@/api/endpoints/group-health';
import { type Group as GroupType, useDeletingGroupIds, useGroupList } from '@/api/endpoints/group';
import { useSearchStore, useToolbarViewOptionsStore } from '@/components/modules/toolbar';
import { VirtualizedGrid } from '@/components/common/VirtualizedGrid';
import { Button } from '@/components/ui/button';
import { useIsMobile } from '@/hooks/use-mobile';

const GROUP_GRID_COLUMNS = { default: 1, md: 2, lg: 3 } as const;

function getGroupItemKey(group: GroupType, index: number) {
    return group.id ?? `group-${index}`;
}

export function Group() {
    const t = useTranslations('group');
    const tCommon = useTranslations('common');
    const isMobile = useIsMobile();
    const { data: groups, isLoading, error, refetch } = useGroupList();
    const deletingIds = useDeletingGroupIds();
    const { data: modelChannels } = useModelChannelList();
    const { data: healthViews, isEnabled: healthEnabled } = useGroupHealthList();
    const modelChannelByKey = useMemo(
        () => new Map(modelChannels?.map((channel) => [memberKey(channel), channel])),
        [modelChannels],
    );
    const healthByGroup = useMemo(
        () => new Map(healthViews?.map((view) => [view.group_id, view])),
        [healthViews],
    );

    const pageKey = 'group' as const;
    const rawSearchTerm = useSearchStore((s) => s.getSearchTerm(pageKey));
    const searchTerm = useDeferredValue(rawSearchTerm);
    const sortField = useToolbarViewOptionsStore((s) => s.getSortField(pageKey));
    const sortOrder = useToolbarViewOptionsStore((s) => s.getSortOrder(pageKey));

    const sortedGroups = useMemo(() => {
        if (!groups) return [];
        return [...groups].sort((a, b) => {
            // 置顶优先：pinned 组排在前面，组内按 pinned_at desc
            if (!!a.pinned !== !!b.pinned) return a.pinned ? -1 : 1;
            if (a.pinned && b.pinned) {
                const ta = a.pinned_at ? new Date(a.pinned_at).getTime() : 0;
                const tb = b.pinned_at ? new Date(b.pinned_at).getTime() : 0;
                if (ta !== tb) return tb - ta;
            }
            const diff = sortField === 'name'
                ? a.name.localeCompare(b.name)
                : (a.id || 0) - (b.id || 0);
            return sortOrder === 'asc' ? diff : -diff;
        });
    }, [groups, sortField, sortOrder]);

    const visibleGroups = useMemo(() => {
        const term = searchTerm.toLowerCase().trim();
        if (!term && !deletingIds.length) return sortedGroups;
        return sortedGroups.filter((group) =>
            !deletingIds.includes(group.id!) && (!term || group.name.toLowerCase().includes(term)));
    }, [sortedGroups, searchTerm, deletingIds]);

    const renderGroupCard = useCallback((group: GroupType) => (
        <GroupCard
            group={group}
            modelChannelByKey={modelChannelByKey}
            healthEnabled={healthEnabled}
            healthView={group.id ? healthByGroup.get(group.id) : undefined}
        />
    ), [modelChannelByKey, healthEnabled, healthByGroup]);

    if (isLoading && !groups) {
        return (
            <div className="grid grid-cols-1 gap-4 md:grid-cols-2 lg:grid-cols-3">
                {Array.from({ length: 6 }).map((_, index) => (
                    <div
                        key={index}
                        className="h-64 animate-pulse rounded-3xl border border-border/70 bg-muted/40"
                    />
                ))}
            </div>
        );
    }

    if (error && !groups) {
        return (
            <div className="flex flex-col items-center justify-center gap-3 rounded-3xl border border-destructive/30 bg-destructive/10 px-4 py-10 text-center">
                <AlertCircle className="size-6 text-destructive" />
                <p className="text-sm text-destructive">
                    {error instanceof Error ? error.message : t('list.loadFailed')}
                </p>
                <Button type="button" variant="outline" size="sm" onClick={() => void refetch()}>
                    {tCommon('retry')}
                </Button>
            </div>
        );
    }

    if (visibleGroups.length === 0) {
        return (
            <div className="flex flex-col items-center justify-center gap-2 rounded-3xl border border-border/70 bg-card/70 px-4 py-12 text-center text-muted-foreground">
                <FolderTree className="size-7 opacity-50" />
                <p className="text-sm">
                    {searchTerm.trim() ? t('list.emptyFiltered') : t('list.empty')}
                </p>
            </div>
        );
    }

    return (
        <VirtualizedGrid
            items={visibleGroups}
            columns={GROUP_GRID_COLUMNS}
            overscan={1}
            estimateItemHeight={isMobile ? 210 : 520}
            gap={isMobile ? 12 : 16}
            getItemKey={getGroupItemKey}
            renderItem={renderGroupCard}
        />
    );
}
