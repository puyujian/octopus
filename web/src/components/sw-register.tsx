'use client';

import { useEffect } from 'react';
import { SW_MESSAGE_TYPE } from '@/lib/sw';

export function ServiceWorkerRegister() {
    useEffect(() => {
        if (typeof window === 'undefined') return;
        if (!('serviceWorker' in navigator)) return;
        if (process.env.NODE_ENV !== 'production') return;

        // 仅在注册前已存在旧 controller 时，才把 controllerchange 视为版本升级并刷新页面；
        // 避免新用户首次访问在 SW 初次安装 + clients.claim() 时触发无意义的整页强制刷新。
        const hadController = Boolean(navigator.serviceWorker.controller);
        let hasRefreshed = false;
        const onControllerChange = () => {
            if (!hadController || hasRefreshed) return;
            hasRefreshed = true;
            window.location.reload();
        };

        const activateUpdate = (registration: ServiceWorkerRegistration) => {
            // First install: no existing controller, so no need to force activation/reload.
            if (!navigator.serviceWorker.controller) return;

            // Prefer `waiting` worker (already installed & waiting to activate).
            const worker = registration.waiting || registration.installing;
            worker?.postMessage({ type: SW_MESSAGE_TYPE.SKIP_WAITING });
        };

        navigator.serviceWorker.addEventListener('controllerchange', onControllerChange);

        navigator.serviceWorker
            .register('./sw.js', { scope: './' })
            .then((registration) => {
                // If an update is already waiting, activate it immediately.
                if (registration.waiting) {
                    activateUpdate(registration);
                }

                registration.update();
                registration.addEventListener('updatefound', () => {
                    const installing = registration.installing;
                    if (!installing) return;
                    installing.addEventListener('statechange', () => {
                        if (installing.state === 'installed') {
                            // When installed + controller exists => an update is ready (likely in `waiting`)
                            activateUpdate(registration);
                        }
                    });
                });
            })
            .catch(() => {
                // ignore
            });

        return () => {
            navigator.serviceWorker.removeEventListener('controllerchange', onControllerChange);
        };
    }, []);

    return null;
}
