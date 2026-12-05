'use client';

import { Component, type ReactNode, type ErrorInfo } from 'react';
import { Button } from '@/components/ui/button';

interface Props {
    children: ReactNode;
    fallback?: ReactNode;
    errorTitle?: string;
    retryLabel?: string;
}

interface State {
    hasError: boolean;
}

export class ErrorBoundary extends Component<Props, State> {
    constructor(props: Props) {
        super(props);
        this.state = { hasError: false };
    }

    static getDerivedStateFromError(): State {
        return { hasError: true };
    }

    componentDidCatch(error: Error, errorInfo: ErrorInfo) {
        console.error('Route component error:', error, errorInfo);
    }

    private handleRetry = () => {
        this.setState({ hasError: false });
    };

    render() {
        if (this.state.hasError) {
            return this.props.fallback ?? (
                <div className="flex flex-col items-center justify-center gap-3 h-64 text-center px-4">
                    <p className="text-sm text-muted-foreground">
                        {this.props.errorTitle ?? 'Something went wrong. Please try again.'}
                    </p>
                    <Button type="button" variant="outline" size="sm" onClick={this.handleRetry}>
                        {this.props.retryLabel ?? 'Retry'}
                    </Button>
                </div>
            );
        }
        return this.props.children;
    }
}
