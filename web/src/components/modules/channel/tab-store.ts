import { create } from 'zustand';
import {
    isChannelJumpTarget,
    isSiteChannelJumpTarget,
    type JumpTarget,
    useJumpStore,
} from '@/stores/jump';

export type ChannelTab = 'site' | 'manual';

const STORAGE_KEY = 'octopus:channel-tab';

function tabFromJump(target: JumpTarget | undefined): ChannelTab | null {
    if (!target) return null;
    if (isSiteChannelJumpTarget(target)) return 'site';
    if (isChannelJumpTarget(target)) return 'manual';
    return null;
}

type ChannelTabState = {
    activeTab: ChannelTab;
    hydrated: boolean;
    setActiveTab: (tab: ChannelTab) => void;
    hydrateTab: () => void;
};

// 首帧固定 'site' 保证 SSR 与客户端 hydration 一致，挂载后再恢复 sessionStorage / pending jump
export const useChannelTabStore = create<ChannelTabState>((set, get) => ({
    activeTab: 'site',
    hydrated: false,
    setActiveTab: (tab) => {
        set({ activeTab: tab, hydrated: true });
        if (typeof window !== 'undefined') {
            try {
                window.sessionStorage.setItem(STORAGE_KEY, tab);
            } catch {
                // ignore (private mode, disabled storage)
            }
        }
    },
    hydrateTab: () => {
        if (get().hydrated || typeof window === 'undefined') return;
        const fromJump = tabFromJump(useJumpStore.getState().pending?.target);
        if (fromJump) {
            set({ activeTab: fromJump, hydrated: true });
            return;
        }
        try {
            const stored = window.sessionStorage.getItem(STORAGE_KEY);
            set({ activeTab: stored === 'manual' ? 'manual' : 'site', hydrated: true });
        } catch {
            set({ hydrated: true });
        }
    },
}));

if (typeof window !== 'undefined') {
    useJumpStore.subscribe((state, prevState) => {
        const pending = state.pending;
        if (!pending) return;
        if (pending.requestId === prevState.pending?.requestId) return;
        const nextTab = tabFromJump(pending.target);
        if (nextTab) useChannelTabStore.getState().setActiveTab(nextTab);
    });
}
