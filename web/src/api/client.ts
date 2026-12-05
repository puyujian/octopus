import { translateApiErrorCode } from './error-i18n';
import type { ApiErrorParams } from './types';
import { ApiRequestError, HttpStatus } from './types';

export const API_BASE_URL = process.env.NEXT_PUBLIC_API_BASE_URL || '.';

export type RequestParams = Record<string, string | number | boolean>;

export interface RequestOptions {
    signal?: AbortSignal;
    timeoutMs?: number;
}

/**
 * 获取认证 Store（延迟导入以避免循环依赖）
 */
let getAuthStore: (() => { token: string | null; logout: () => void }) | null = null;

export function setAuthStoreGetter(getter: () => { token: string | null; logout: () => void }) {
    getAuthStore = getter;
}

/**
 * 全局错误处理
 */
const handleError = (error: ApiRequestError, requestToken: string | null) => {
    console.error('API Error:', error);

    // 401 未授权：仅当请求发出的 token 仍是当前会话 token 时才执行登出，
    // 防止旧会话迟到的 401 响应把刚重新登录的新会话清掉。
    if (error.code === HttpStatus.UNAUTHORIZED && getAuthStore) {
        const store = getAuthStore();
        if (requestToken && store.token === requestToken) {
            store.logout();
        }
    }
};

function isApiErrorParams(value: unknown): value is ApiErrorParams {
    if (!value || typeof value !== 'object' || Array.isArray(value)) {
        return false;
    }
    return Object.values(value).every((item) => (
        item === null ||
        item === undefined ||
        typeof item === 'string' ||
        typeof item === 'number' ||
        typeof item === 'boolean'
    ));
}

/**
 * 处理响应
 */
async function handleResponse<T>(response: Response, requestToken: string | null): Promise<T> {
    const contentType = response.headers.get('content-type') || '';
    const isJson = contentType.includes('application/json');

    // 先统一读取文本，避免 204 / 空体 / 网关错误页在 response.json() 直接抛出 SyntaxError
    const rawText = response.status === HttpStatus.NO_CONTENT ? '' : await response.text();
    let data: unknown = rawText;

    if (rawText.trim().length > 0 && isJson) {
        try {
            data = JSON.parse(rawText);
        } catch {
            data = rawText;
        }
    } else if (rawText.length === 0) {
        data = null;
    }

    if (!response.ok) {
        const rawMessage = (data && typeof data === 'object' && 'message' in data && typeof data.message === 'string')
            ? data.message
            : (typeof data === 'string' && data.trim() ? data : response.statusText);
        const errorCode = (data && typeof data === 'object' && 'error_code' in data && typeof data.error_code === 'string')
            ? data.error_code
            : undefined;
        const errorParams = (data && typeof data === 'object' && 'params' in data && isApiErrorParams(data.params))
            ? data.params
            : undefined;
        const error = new ApiRequestError({
            code: response.status,
            errorCode,
            rawMessage,
            params: errorParams,
            message: translateApiErrorCode(errorCode, rawMessage, errorParams),
        });

        handleError(error, requestToken);
        throw error;
    }

    // 如果是标准的 ApiResponse 格式，返回 data 字段
    if (data && typeof data === 'object' && 'data' in data) {
        return data.data as T;
    }

    return data as T;
}

/**
 * 构建带可选超时的 AbortSignal
 */
function createRequestSignal(options?: RequestOptions): { signal?: AbortSignal; cleanup: () => void } {
    const externalSignal = options?.signal;
    const timeoutMs = options?.timeoutMs;

    if (!timeoutMs || timeoutMs <= 0) {
        return { signal: externalSignal, cleanup: () => {} };
    }

    const controller = new AbortController();
    const timer = setTimeout(() => {
        controller.abort(new DOMException('Request timeout', 'TimeoutError'));
    }, timeoutMs);

    const onExternalAbort = () => {
        controller.abort(externalSignal?.reason);
    };

    if (externalSignal) {
        if (externalSignal.aborted) {
            clearTimeout(timer);
            controller.abort(externalSignal.reason);
        } else {
            externalSignal.addEventListener('abort', onExternalAbort, { once: true });
        }
    }

    return {
        signal: controller.signal,
        cleanup: () => {
            clearTimeout(timer);
            externalSignal?.removeEventListener('abort', onExternalAbort);
        },
    };
}

/**
 * 发送请求
 */
async function request<T>(
    method: string,
    path: string,
    body?: BodyInit,
    params?: RequestParams,
    options?: RequestOptions,
): Promise<T> {
    // 构建 URL
    const searchParams = params ? new URLSearchParams(
        Object.entries(params).map(([k, v]) => [k, String(v)])
    ).toString() : '';
    const url = `${API_BASE_URL}${path}${searchParams ? `?${searchParams}` : ''}`;

    // 构建请求头
    const headers = new Headers();

    // 只在有 body 时设置 Content-Type
    if (body !== undefined) {
        headers.set('Content-Type', 'application/json');
    }

    // 添加 Authorization - 从 zustand store 获取 token 快照
    let requestToken: string | null = null;
    if (typeof window !== 'undefined' && getAuthStore) {
        const store = getAuthStore();
        if (store.token) {
            requestToken = store.token;
            headers.set('Authorization', `Bearer ${store.token}`);
        }
    }

    const { signal, cleanup } = createRequestSignal(options);

    try {
        const response = await fetch(url.toString(), {
            method,
            headers,
            body,
            signal,
        });

        return await handleResponse<T>(response, requestToken);
    } finally {
        cleanup();
    }
}

/**
 * API 客户端 - 基础 HTTP 方法
 */
export const apiClient = {
    /**
     * GET 请求
     */
    get: <T>(path: string, params?: RequestParams, options?: RequestOptions): Promise<T> =>
        request<T>('GET', path, undefined, params, options),

    /**
     * POST 请求
     */
    post: <T>(path: string, data?: unknown, params?: RequestParams, options?: RequestOptions): Promise<T> =>
        request<T>('POST', path, data !== undefined ? JSON.stringify(data) : undefined, params, options),

    /**
     * PUT 请求
     */
    put: <T>(path: string, data?: unknown, params?: RequestParams, options?: RequestOptions): Promise<T> =>
        request<T>('PUT', path, data !== undefined ? JSON.stringify(data) : undefined, params, options),

    /**
     * DELETE 请求
     */
    delete: <T>(path: string, params?: RequestParams, options?: RequestOptions): Promise<T> =>
        request<T>('DELETE', path, undefined, params, options),

    /**
     * PATCH 请求
     */
    patch: <T>(path: string, data?: unknown, params?: RequestParams, options?: RequestOptions): Promise<T> =>
        request<T>('PATCH', path, data !== undefined ? JSON.stringify(data) : undefined, params, options),
};
