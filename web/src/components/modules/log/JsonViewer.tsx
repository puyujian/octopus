'use client';

import JsonView from '@uiw/react-json-view';
import { githubDarkTheme } from '@uiw/react-json-view/githubDark';
import { githubLightTheme } from '@uiw/react-json-view/githubLight';

export default function LazyJsonViewer({
    value,
    isDark,
}: {
    value: object;
    isDark: boolean;
}) {
    return (
        <JsonView
            value={value}
            style={{
                ...(isDark ? githubDarkTheme : githubLightTheme),
                fontSize: '12px',
                fontFamily: 'ui-monospace, SFMono-Regular, "SF Mono", Menlo, Consolas, monospace',
                backgroundColor: 'transparent',
            }}
            displayDataTypes={false}
            displayObjectSize={false}
            collapsed={false}
        />
    );
}
