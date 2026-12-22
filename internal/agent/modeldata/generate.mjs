import { writeFileSync, readFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { builtinProviders, getBuiltinModels } from '../../../packages/agent/node_modules/@earendil-works/pi-ai/dist/providers/all.js';

const here = dirname(fileURLToPath(import.meta.url));
const root = resolve(here, '../../..');
const envSource = readFileSync(resolve(root, 'packages/agent/node_modules/@earendil-works/pi-ai/dist/env-api-keys.js'), 'utf8');
const envMap = {};
for (const match of envSource.matchAll(/^\s*"?([a-z0-9-]+)"?:\s*"([A-Z][A-Z0-9_]*)",?\s*$/gm)) {
  envMap[match[1]] = [match[2]];
}
envMap.anthropic = ['ANTHROPIC_AUTH_TOKEN', 'ANTHROPIC_OAUTH_TOKEN', 'ANTHROPIC_API_KEY'];
envMap['github-copilot'] = ['COPILOT_GITHUB_TOKEN'];
// Bedrock and Vertex support ambient cloud credentials whose required variable
// combinations are not a single API key. They are still configurable through
// Pi's stored credentials; GOOGLE_CLOUD_API_KEY is Vertex's simple key path.
envMap['amazon-bedrock'] = [];
const envGroups = Object.fromEntries(Object.entries(envMap).map(([provider, names]) => [provider, names.map((name) => [name])]));
envGroups.anthropic = envMap.anthropic.map((name) => [name]);
envGroups['cloudflare-workers-ai'] = [['CLOUDFLARE_API_KEY', 'CLOUDFLARE_ACCOUNT_ID']];
envGroups['cloudflare-ai-gateway'] = [['CLOUDFLARE_API_KEY', 'CLOUDFLARE_ACCOUNT_ID', 'CLOUDFLARE_GATEWAY_ID']];

const catalog = {
  providers: builtinProviders().map((provider) => ({
    id: provider.id,
    name: provider.name,
    ...(provider.auth?.apiKey?.name ? { apiKeyName: provider.auth.apiKey.name } : {}),
    envVars: envMap[provider.id] ?? [],
    envGroups: envGroups[provider.id] ?? [],
    oauth: Boolean(provider.auth?.oauth),
    models: getBuiltinModels(provider.id).map((model) => ({
      id: model.id,
      name: model.name,
      reasoning: Boolean(model.reasoning),
      ...(model.thinkingLevelMap ? { thinkingLevelMap: model.thinkingLevelMap } : {}),
      ...(model.input ? { input: model.input } : {}),
    })),
  })),
};
writeFileSync(resolve(here, 'catalog.json'), JSON.stringify(catalog) + '\n');
console.log(`${catalog.providers.length} providers, ${catalog.providers.reduce((sum, provider) => sum + provider.models.length, 0)} chat models`);
