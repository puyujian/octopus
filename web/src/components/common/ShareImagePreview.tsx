'use client';

import { useEffect, useState, type RefObject } from 'react';
import { Dialog, DialogContent, DialogTitle } from '@/components/ui/dialog';
import { Copy, Download, Loader2, Share2, X } from 'lucide-react';
import { useTranslations } from 'next-intl';
import dayjs from 'dayjs';
import { toast } from '@/components/common/Toast';

export type ShareImage = { url: string; blob: Blob };

export async function captureShareImage(node: HTMLElement): Promise<ShareImage> {
    const { snapdom } = await import('@zumer/snapdom');
    const blob = await snapdom.toBlob(node, {
        type: 'png',
        scale: 2,
        embedFonts: true,
        exclude: ['[data-share-exclude]'],
        excludeMode: 'remove',
    });
    return { url: URL.createObjectURL(blob), blob };
}

const BUTTON_CLASS = 'flex size-10 items-center justify-center rounded-xl border border-border bg-card text-muted-foreground transition-colors hover:text-foreground active:scale-95';

export function ShareImageButton({ target }: { target: RefObject<HTMLElement | null> }) {
    const t = useTranslations('common.share');
    const [image, setImage] = useState<ShareImage | null>(null);
    const [loading, setLoading] = useState(false);
    const capture = async () => {
        if (!target.current) return;
        setLoading(true);
        try {
            setImage(await captureShareImage(target.current));
        } catch {
            toast.error(t('failed'));
        } finally {
            setLoading(false);
        }
    };
    return (
        <>
            <button type="button" className={BUTTON_CLASS} onClick={capture} disabled={loading}
                aria-label={t('share')} title={t('share')} data-share-exclude>
                {loading ? <Loader2 className="size-4 animate-spin" /> : <Share2 className="size-4" />}
            </button>
            <ShareImagePreview image={image} onClose={() => setImage(null)} />
        </>
    );
}

// 分享图预览：复制到剪贴板 / 下载 / 关闭。一直挂载，image 为空时不渲染。
export function ShareImagePreview({ image, onClose }: { image: ShareImage | null; onClose: () => void }) {
    const t = useTranslations('common');

    // 换图、关闭或卸载时释放临时对象 URL
    useEffect(() => () => {
        if (image) URL.revokeObjectURL(image.url);
    }, [image]);

    if (!image) return null;

    const handleCopy = async () => {
        try {
            await navigator.clipboard.write([new ClipboardItem({ 'image/png': image.blob })]);
            toast.success(t('copy.success'));
        } catch {
            toast.error(t('copy.failed'));
        }
    };

    const handleDownload = () => {
        const link = document.createElement('a');
        link.href = image.url;
        link.download = `octopus-${dayjs().format('YYYYMMDD')}.png`;
        link.click();
    };

    return (
        <Dialog open onOpenChange={(open) => { if (!open) onClose(); }}>
            <DialogContent showCloseButton={false} aria-describedby={undefined}
                className="z-[100] flex max-w-[calc(100%-2rem)] flex-col items-center gap-3 rounded-2xl p-4 sm:max-w-4xl">
                <DialogTitle className="sr-only">{t('share.share')}</DialogTitle>
                {/* eslint-disable-next-line @next/next/no-img-element -- 本地生成的 blob 图，用不上 next/image */}
                <img
                    src={image.url}
                    alt={t('share.share')}
                    className="max-h-[75vh] min-h-0 w-auto max-w-full rounded-2xl border border-border object-contain"
                />
                <div className="flex shrink-0 items-center gap-2">
                    <button type="button" onClick={handleCopy} aria-label={t('share.copy')} title={t('share.copy')} className={BUTTON_CLASS}>
                        <Copy className="size-4" />
                    </button>
                    <button type="button" onClick={handleDownload} aria-label={t('share.download')} title={t('share.download')} className={BUTTON_CLASS}>
                        <Download className="size-4" />
                    </button>
                    <button type="button" onClick={onClose} aria-label={t('share.close')} title={t('share.close')} className={BUTTON_CLASS}>
                        <X className="size-4" />
                    </button>
                </div>
            </DialogContent>
        </Dialog>
    );
}
