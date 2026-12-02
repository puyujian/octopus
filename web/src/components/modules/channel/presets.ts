import { ChannelType, type ConcreteChannelType } from '@/api/endpoints/channel';

type ChannelPreset = { name: string; url: string; type: ConcreteChannelType };

export const channelPresets: ChannelPreset[] = [
    { name: 'OpenAI Responses', url: 'https://api.openai.com/v1', type: ChannelType.OpenAIResponse },
    { name: 'OpenAI Chat', url: 'https://api.openai.com/v1', type: ChannelType.OpenAIChat },
    { name: 'Anthropic', url: 'https://api.anthropic.com/v1', type: ChannelType.Anthropic },
    { name: 'Google Gemini', url: 'https://generativelanguage.googleapis.com/v1beta', type: ChannelType.Gemini },
    { name: 'Volcengine Ark', url: 'https://ark.cn-beijing.volces.com/api/v3', type: ChannelType.OpenAIChat },
    { name: 'Volcengine Ark Coding Plan', url: 'https://ark.cn-beijing.volces.com/api/coding/v3', type: ChannelType.OpenAIChat },
    { name: 'DeepSeek', url: 'https://api.deepseek.com/v1', type: ChannelType.OpenAIChat },
    { name: 'OpenRouter', url: 'https://openrouter.ai/api/v1', type: ChannelType.OpenAIChat },
    { name: 'Groq', url: 'https://api.groq.com/openai/v1', type: ChannelType.OpenAIChat },
    { name: 'Qwen', url: 'https://dashscope.aliyuncs.com/compatible-mode/v1', type: ChannelType.OpenAIChat },
    { name: 'Qwen Token Plan', url: 'https://token-plan.maas.qianwenaiapi.com/compatible-mode/v1', type: ChannelType.OpenAIChat },
    { name: 'Moonshot', url: 'https://api.moonshot.cn/v1', type: ChannelType.OpenAIChat },
    { name: 'Kimi Code', url: 'https://api.kimi.com/coding/v1', type: ChannelType.OpenAIChat },
    { name: 'GLM', url: 'https://open.bigmodel.cn/api/paas/v4', type: ChannelType.OpenAIChat },
    { name: 'GLM Coding Plan', url: 'https://open.bigmodel.cn/api/coding/paas/v4', type: ChannelType.OpenAIChat },
    { name: 'xAI', url: 'https://api.x.ai/v1', type: ChannelType.OpenAIChat },
    { name: 'SiliconFlow', url: 'https://api.siliconflow.cn/v1', type: ChannelType.OpenAIChat },
    { name: 'Azure OpenAI', url: '', type: ChannelType.OpenAIChat },
    { name: 'New API', url: '', type: ChannelType.OpenAIChat },
];
