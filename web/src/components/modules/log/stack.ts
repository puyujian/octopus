import type { RelayLog } from '@/api/endpoints/log';

interface LogRow {
    log: RelayLog;
    stack?: { ids: number[]; expanded: boolean };
}

function isFailed(log: RelayLog) {
    return !log.pending && (log.success === false || (log.success === undefined && !!log.error));
}

export function groupLogRows(logs: RelayLog[], expandedIDs: ReadonlySet<number>): LogRow[] {
    const rows: LogRow[] = [];
    for (let start = 0; start < logs.length;) {
        const head = logs[start];
        let end = start + 1;
        if (isFailed(head)) {
            while (end < logs.length && isFailed(logs[end]) &&
                logs[end].request_model_name === head.request_model_name &&
                (logs[end].request_api_key_name ?? '') === (head.request_api_key_name ?? '')) {
                end++;
            }
        }
        if (end - start === 1) {
            rows.push({ log: head });
        } else {
            const run = logs.slice(start, end);
            const ids = run.map((log) => log.id);
            const expanded = ids.some((id) => expandedIDs.has(id));
            rows.push({ log: head, stack: { ids, expanded } });
            if (expanded) {
                for (const log of run.slice(1)) {
                    rows.push({ log });
                }
            }
        }
        start = end;
    }
    return rows;
}
