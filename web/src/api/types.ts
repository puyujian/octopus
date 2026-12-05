/**
 * API 响应基础类型
 */
export type ApiErrorParams = Record<string, string | number | boolean | null | undefined>;

export interface ApiResponse<T = unknown> {
    code?: number;
    error_code?: string;
    message?: string;
    params?: ApiErrorParams;
    data?: T;
}

/**
 * API 错误响应
 */
export interface ApiError {
    code: number;
    message: string;
    errorCode?: string;
    rawMessage?: string;
    params?: ApiErrorParams;
}

/**
 * 标准 API Error 类，兼容 instanceof Error 判断
 */
export class ApiRequestError extends Error implements ApiError {
    code: number;
    errorCode?: string;
    rawMessage?: string;
    params?: ApiErrorParams;

    constructor(init: ApiError) {
        super(init.message);
        this.name = 'ApiRequestError';
        this.code = init.code;
        this.errorCode = init.errorCode;
        this.rawMessage = init.rawMessage;
        this.params = init.params;
        Object.setPrototypeOf(this, new.target.prototype);
    }
}

/**
 * 分页请求参数
 */
export interface PaginationParams {
    page: number;
    page_size: number;
}

/**
 * 分页响应数据
 */
export interface PaginatedResponse<T> {
    items: T[];
    total: number;
    page: number;
    page_size: number;
    total_pages: number;
}

/**
 * HTTP 状态码常量
 */
export const HttpStatus = {
    OK: 200,
    CREATED: 201,
    NO_CONTENT: 204,
    BAD_REQUEST: 400,
    UNAUTHORIZED: 401,
    FORBIDDEN: 403,
    NOT_FOUND: 404,
    CONFLICT: 409,
    INTERNAL_SERVER_ERROR: 500,
} as const;

export type HttpStatusCode = typeof HttpStatus[keyof typeof HttpStatus];
