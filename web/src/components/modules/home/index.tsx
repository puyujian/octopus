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
        <PageWrapper className="h-full min-h-0 overflow-y-auto overscroll-contain space-y-6 pb-24 md:pb-4 rounded-t-3xl">
            <div ref={dashboard} className="space-y-6 bg-background">
                <div className="flex justify-end gap-2" data-share-exclude>
                    <button type="button" className="grid size-10 place-items-center rounded-xl border border-border bg-card"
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
    );
}
