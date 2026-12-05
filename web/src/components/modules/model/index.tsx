'use client';

import { useCallback, useDeferredValue, useMemo } from 'react';
import { AlertCircle, Sparkles } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { type LLMInfo, useModelList } from '@/api/endpoints/model';
import { ModelItem } from './Item';
import { useSearchStore, useToolbarViewOptionsStore } from '@/components/modules/toolbar';
import { VirtualizedGrid } from '@/components/common/VirtualizedGrid';
import { Button } from '@/components/ui/button';
import { cn } from '@/lib/utils';
import { useIsMobile } from '@/hooks/use-mobile';

const MODEL_GRID_COLUMNS = { default: 1, md: 2, lg: 3 } as const;

function getModelItemKey(model: LLMInfo) {
    return `model-${model.name}`;
}

export function Model() {
    const t = useTranslations('model');
    const tCommon = useTranslations('common');
    const isMobile = useIsMobile();
    const { data: models, isLoading, error, refetch } = useModelList();
    const pageKey = 'model' as const;
    const rawSearchTerm = useSearchStore((s) => s.getSearchTerm(pageKey));
    const searchTerm = useDeferredValue(rawSearchTerm);
    const layout = useToolbarViewOptionsStore((s) => s.getLayout(pageKey));
    const sortOrder = useToolbarViewOptionsStore((s) => s.getSortOrder(pageKey));

    const sortedModels = useMemo(() => {
        if (!models) return [];
        return [...models].sort((a, b) =>
            sortOrder === 'asc' ? a.name.localeCompare(b.name) : b.name.localeCompare(a.name)
        );
    }, [models, sortOrder]);

    const visibleModels = useMemo(() => {
        const term = searchTerm.toLowerCase().trim();
        return !term ? sortedModels : sortedModels.filter((m) => m.name.toLowerCase().includes(term));
    }, [sortedModels, searchTerm]);

    const renderModelItem = useCallback(
        (model: LLMInfo) => <ModelItem model={model} layout={layout} />,
        [layout],
    );

    if (isLoading && !models) {
        return (
            <div className={cn('grid gap-4', layout === 'list' ? 'grid-cols-1' : 'grid-cols-1 md:grid-cols-2 lg:grid-cols-3')}>
                {Array.from({ length: layout === 'list' ? 5 : 9 }).map((_, index) => (
                    <div
                        key={index}
                        className="h-28 animate-pulse rounded-3xl border border-border/70 bg-muted/40"
                    />
                ))}
            </div>
        );
    }

    if (error && !models) {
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

    if (visibleModels.length === 0) {
        return (
            <div className="flex flex-col items-center justify-center gap-2 rounded-3xl border border-border/70 bg-card/70 px-4 py-12 text-center text-muted-foreground">
                <Sparkles className="size-7 opacity-50" />
                <p className="text-sm">
                    {searchTerm.trim() ? t('list.emptyFiltered') : t('list.empty')}
                </p>
            </div>
        );
    }

    return (
        <VirtualizedGrid
            items={visibleModels}
            layout={layout}
            columns={MODEL_GRID_COLUMNS}
            estimateItemHeight={isMobile ? 164 : 112}
            gap={isMobile ? 12 : 16}
            getItemKey={getModelItemKey}
            renderItem={renderModelItem}
        />
    );
}
