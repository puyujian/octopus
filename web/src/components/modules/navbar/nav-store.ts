import { create } from 'zustand';
import { persist } from 'zustand/middleware';

export type NavItem = 'home' | 'site' | 'channel' | 'group' | 'model' | 'log' | 'setting';

const NAV_ORDER: NavItem[] = ['home', 'site', 'channel', 'group', 'model', 'log', 'setting'];
const VALID_NAV_SET = new Set<string>(NAV_ORDER);

export function parseNavItemFromHash(hash: string): NavItem | null {
    const cleaned = hash.replace(/^#\/?/, '').split('?')[0].trim().toLowerCase();
    return VALID_NAV_SET.has(cleaned) ? (cleaned as NavItem) : null;
}

interface NavState {
    activeItem: NavItem;
    prevItem: NavItem | null;
    direction: number;
    setActiveItem: (item: NavItem, options?: { syncHash?: boolean }) => void;
}

export const useNavStore = create<NavState>()(
    persist(
        (set, get) => ({
            activeItem: 'home',
            prevItem: null,
            direction: 0,
            setActiveItem: (item, options) => {
                const { activeItem } = get();
                if (activeItem === item) {
                    if (options?.syncHash !== false && typeof window !== 'undefined') {
                        const targetHash = `#${item}`;
                        if (window.location.hash !== targetHash) {
                            window.history.replaceState(null, '', targetHash);
                        }
                    }
                    return;
                }

                const currentIndex = NAV_ORDER.indexOf(activeItem);
                const newIndex = NAV_ORDER.indexOf(item);
                const direction = newIndex > currentIndex ? 1 : -1;

                set({
                    activeItem: item,
                    prevItem: activeItem,
                    direction,
                });

                if (options?.syncHash !== false && typeof window !== 'undefined') {
                    const targetHash = `#${item}`;
                    if (window.location.hash !== targetHash) {
                        window.history.pushState(null, '', targetHash);
                    }
                }
            },
        }),
        {
            name: 'nav-storage',
            // 静态导出 HTML 首帧固定渲染 'home'，挂载后再显式 rehydrate，避免深层 hydration mismatch
            skipHydration: true,
        }
    )
);

/**
 * 将 URL hash 与导航状态双向同步：
 * - 挂载后先恢复 localStorage 持久化状态，再由 URL hash 优先覆盖
 * - 监听 hashchange / popstate 支持浏览器前进/后退
 */
export function syncNavWithHash(): () => void {
    if (typeof window === 'undefined') return () => {};

    const applyHash = () => {
        const fromHash = parseNavItemFromHash(window.location.hash);
        if (fromHash) {
            useNavStore.getState().setActiveItem(fromHash, { syncHash: false });
        } else {
            const current = useNavStore.getState().activeItem;
            window.history.replaceState(null, '', `#${current}`);
        }
    };

    // 先同步/异步恢复持久化导航项，随后按 URL hash 优先对齐
    const rehydrateResult = useNavStore.persist.rehydrate();
    if (rehydrateResult && typeof (rehydrateResult as Promise<void>).then === 'function') {
        void (rehydrateResult as Promise<void>).then(applyHash);
    } else {
        applyHash();
    }

    const onHashChange = () => {
        const fromHash = parseNavItemFromHash(window.location.hash);
        if (fromHash) {
            useNavStore.getState().setActiveItem(fromHash, { syncHash: false });
        }
    };

    window.addEventListener('hashchange', onHashChange);
    window.addEventListener('popstate', onHashChange);

    return () => {
        window.removeEventListener('hashchange', onHashChange);
        window.removeEventListener('popstate', onHashChange);
    };
}
