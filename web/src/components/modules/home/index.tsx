'use client';

import { useRef, useState } from 'react';
import { Eye, EyeOff } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { ShareImageButton } from '@/components/common/ShareImagePreview';
import { Activity } from './activity';
import { StatsChart } from './chart';
import { GroupHealthSummaryStrip } from './group-health-summary-strip';
import { Rank } from './rank';
import { PageWrapper } from '@/components/common/PageWrapper';

export function Home() {
    const t = useTranslations('common.share');
    const dashboard = useRef<HTMLDivElement>(null);
    const [hideNames, setHideNames] = useState(false);
    return (
        <div className="h-full min-h-0 overflow-hidden rounded-t-2xl sm:rounded-t-3xl">
            <div className="h-full overflow-y-auto overscroll-y-contain touch-pan-y pb-[calc(4.75rem+env(safe-area-inset-bottom))] md:pb-4 [-webkit-overflow-scrolling:touch]">
                <PageWrapper childLayout={false} className="space-y-4 sm:space-y-6">
                    <div ref={dashboard} className="space-y-4 sm:space-y-6 bg-background">
                        <div className="flex justify-end gap-2" data-share-exclude>
                            <button type="button" className="grid size-10 place-items-center rounded-xl border border-border bg-card transition-[transform,color,background-color,border-color] duration-150 hover:bg-muted/60 active:scale-95"
                                aria-label={t('hideChannelName')} aria-pressed={hideNames} title={t('hideChannelName')}
                                onClick={() => setHideNames((value) => !value)}>
                                {hideNames ? <EyeOff className="size-4" /> : <Eye className="size-4" />}
                            </button>
                            <ShareImageButton target={dashboard} />
                        </div>
                        <StatsChart />
                        <div data-share-exclude><GroupHealthSummaryStrip /></div>
                        <Activity />
                        <Rank hideNames={hideNames} />
                    </div>
                </PageWrapper>
            </div>
        </div>
    );
}
