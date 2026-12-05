'use client';

import { lazy, Suspense, useState } from 'react';
import { useProxyPoolDialogStore } from './dialog-store';

const LazyProxyPoolDialog = lazy(() =>
    import('./ProxyPoolDialog').then((m) => ({ default: m.ProxyPoolDialog }))
);

/**
 * 轻量宿主：首次打开代理池弹窗前完全不加载组件与发起请求；
 * 一旦打开过则保留挂载以保证关闭退场动画流畅，关闭期间由内部 enabled: isOpen 停止后台刷新。
 */
export function ProxyPoolDialogHost() {
    const isOpen = useProxyPoolDialogStore((state) => state.isOpen);
    const [everOpened, setEverOpened] = useState(false);

    if (isOpen && !everOpened) {
        setEverOpened(true);
    }

    if (!isOpen && !everOpened) return null;

    return (
        <Suspense fallback={null}>
            <LazyProxyPoolDialog />
        </Suspense>
    );
}
