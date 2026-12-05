'use client';

import { lazy, Suspense } from 'react';
import { useProxyPoolDialogStore } from './dialog-store';

const LazyProxyPoolDialog = lazy(() =>
    import('./ProxyPoolDialog').then((m) => ({ default: m.ProxyPoolDialog }))
);

/**
 * 轻量宿主：仅在用户打开代理池弹窗时才加载组件与发起代理池列表请求，
 * 避免关闭状态下首屏打包与后台每 30s 轮询。
 */
export function ProxyPoolDialogHost() {
    const isOpen = useProxyPoolDialogStore((state) => state.isOpen);

    if (!isOpen) return null;

    return (
        <Suspense fallback={null}>
            <LazyProxyPoolDialog />
        </Suspense>
    );
}
