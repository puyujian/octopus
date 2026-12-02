import { useState } from 'react';
import {
    MorphingDialogClose,
    MorphingDialogTitle,
    MorphingDialogDescription,
    useMorphingDialog,
} from '@/components/ui/morphing-dialog';
import { useCreateChannel, ChannelType, AutoGroupType } from '@/api/endpoints/channel';
import { useTranslations } from 'next-intl';
import { toast } from '@/components/common/Toast';
import { ChannelForm, type ChannelFormData } from './Form';

export function CreateDialogContent() {
    const { setIsOpen } = useMorphingDialog();
    const createChannel = useCreateChannel();
    const [formData, setFormData] = useState<ChannelFormData>({
        name: '',
        type: ChannelType.Auto,
        base_urls: [{ url: '', delay: 0 }],
        custom_header: [],
        ws_mode: 'inherit',
        proxy_mode: 'direct',
        proxy_config_id: null,
        param_override: '',
        keys: [{ enabled: true, channel_key: '', remark: '' }],
        model: '',
        custom_model: '',
        auto_sync: false,
        auto_group: AutoGroupType.None,
        enabled: true,
        match_regex: '',
        model_routes: { fallback_type: ChannelType.OpenAIChat, overrides: {}, learned: {} },
        reset_learned_models: [],
    });
    const t = useTranslations('channel.create');
    const tProxy = useTranslations('proxyPool');

    const handleSubmit = (event: React.FormEvent<HTMLFormElement>) => {
        event.preventDefault();
        const normalizedBaseUrls = (formData.base_urls ?? []).filter((u) => u.url.trim()).map((u) => ({
            url: u.url.trim(),
            delay: Number(u.delay || 0),
        }));
        const normalizedKeys = formData.keys
            .filter((k) => k.channel_key.trim())
            .map((k) => ({ enabled: k.enabled, channel_key: k.channel_key, remark: k.remark ?? '' }));
        const normalizedHeaders = (formData.custom_header ?? [])
            .map((h) => ({ header_key: h.header_key.trim(), header_value: h.header_value }))
            .filter((h) => h.header_key && h.header_value !== '');

        const paramOverride = formData.param_override.trim();
        if (formData.proxy_mode === 'pool' && !formData.proxy_config_id) {
            toast.error(tProxy('selectRequired'));
            return;
        }
        createChannel.mutate(
            {
                name: formData.name,
                type: formData.type,
                enabled: formData.enabled,
                base_urls: normalizedBaseUrls,
                keys: normalizedKeys,
                model: formData.model,
                custom_model: formData.custom_model,
                proxy_mode: formData.proxy_mode,
                proxy_config_id: formData.proxy_mode === 'pool' ? formData.proxy_config_id : null,
                auto_sync: formData.auto_sync,
                auto_group: formData.auto_group,
                custom_header: normalizedHeaders,
                ws_mode: formData.ws_mode,
                param_override: paramOverride,
                match_regex: formData.match_regex.trim(),
                model_routes: {
                    fallback_type: formData.model_routes.fallback_type,
                    overrides: formData.model_routes.overrides ?? {},
                },
            },
            {
                onSuccess: () => {
                    setFormData({
                        name: '',
                        type: ChannelType.Auto,
                        base_urls: [{ url: '', delay: 0 }],
                        custom_header: [],
                        ws_mode: 'inherit',
                        proxy_mode: 'direct',
                        proxy_config_id: null,
                        param_override: '',
                        keys: [{ enabled: true, channel_key: '', remark: '' }],
                        model: '',
                        custom_model: '',
                        auto_sync: false,
                        auto_group: AutoGroupType.None,
                        enabled: true,
                        match_regex: '',
                        model_routes: { fallback_type: ChannelType.OpenAIChat, overrides: {}, learned: {} },
                        reset_learned_models: [],
                    });
                    setIsOpen(false);
                },
                onError: (error) => toast.error(error.message),
            });
    };

    return (
        <div className="flex h-auto max-h-full min-h-0 w-full min-w-0 flex-col">
            <MorphingDialogTitle className="shrink-0">
                <header className="mb-6 flex items-center justify-between">
                    <h2 className="text-2xl font-bold text-card-foreground">{t('dialogTitle')}</h2>
                    <MorphingDialogClose
                        className="relative right-0 top-0"
                        variants={{
                            initial: { opacity: 0, scale: 0.8 },
                            animate: { opacity: 1, scale: 1 },
                            exit: { opacity: 0, scale: 0.8 }
                        }}
                    />
                </header>
            </MorphingDialogTitle>
            <MorphingDialogDescription disableLayoutAnimation className="flex-none overflow-visible">
                <ChannelForm
                    formData={formData}
                    onFormDataChange={setFormData}
                    onSubmit={handleSubmit}
                    isPending={createChannel.isPending}
                    submitText={t('submit')}
                    pendingText={t('submitting')}
                    idPrefix="new-channel"
                    showPresets
                />
            </MorphingDialogDescription>
        </div>
    );
}
