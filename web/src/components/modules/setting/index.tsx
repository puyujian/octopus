'use client';

import { PageWrapper } from '@/components/common/PageWrapper';
import { SettingAppearance } from './Appearance';
import { SettingAPIKey } from './APIKey';
import { SettingAccount } from './Account';
import { SettingInfo } from './Info';
import { SettingNetwork } from './Network';
import { SettingReliability } from './Reliability';
import { SettingSyncTasks } from './SyncTasks';
import { SettingData } from './Data';
import { SettingWebDAVBackup } from './WebDAVBackup';

export function Setting() {
    return (
        <div className="h-full min-h-0 overflow-hidden rounded-t-2xl sm:rounded-t-3xl">
            <div className="h-full overflow-y-auto overscroll-y-contain touch-pan-y [-webkit-overflow-scrolling:touch]">
                <PageWrapper animateChildren={false} className="flex flex-col gap-3.5 pb-[calc(4.75rem+env(safe-area-inset-bottom))] md:block md:columns-2 md:gap-4 md:pb-4 *:min-w-0 md:*:mb-4 md:*:break-inside-avoid">
                    <SettingAPIKey key="setting-apikey" />
                    <SettingInfo key="setting-info" />
                    <SettingAppearance key="setting-appearance" />
                    <SettingNetwork key="setting-network" />
                    <SettingAccount key="setting-account" />
                    <SettingReliability key="setting-reliability" />
                    <SettingSyncTasks key="setting-sync-tasks" />
                    <SettingData key="setting-data" />
                    <SettingWebDAVBackup key="setting-webdav-backup" />
                </PageWrapper>
            </div>
        </div>
    );
}
