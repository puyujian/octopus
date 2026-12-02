export const SW_MESSAGE_TYPE = {
    SKIP_WAITING: 'SKIP_WAITING',
    CLEAR_CACHE: 'CLEAR_CACHE',
    CACHE_CLEARED: 'CACHE_CLEARED',
} as const;

export type SwMessageType = (typeof SW_MESSAGE_TYPE)[keyof typeof SW_MESSAGE_TYPE];

// Keep in sync with web/public/sw.js.
export function isOctopusCacheName(name: string, appPath: string) {
    const prefix = appPath === '/' ? 'octopus' : `octopus-${encodeURIComponent(appPath)}`;
    return name.startsWith(`${prefix}-app-`) || name.startsWith(`${prefix}-static-`);
}
