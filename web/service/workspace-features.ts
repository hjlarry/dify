import { consoleQuery } from './console'

export type ClassicFeature =
  | 'enable_installed_apps'
  | 'enable_external_agents'
  | 'enable_api_based_extension'
  | 'enable_snippets'
  | 'enable_annotation_reply'
  | 'enable_app_audio_toggles'
  | 'enable_completion_create'

// A successful 1.21.1 response omits these flags. A pending response grants nothing.
export const workspaceFeatureOptions = (feature: ClassicFeature) =>
  consoleQuery.features.get.queryOptions({
    select: (features) => features[feature] !== false,
  })

export const appControlOptions = () =>
  consoleQuery.features.get.queryOptions({
    select: (features) => ({
      audio: features.enable_app_audio_toggles !== false,
      annotations: features.enable_annotation_reply !== false,
    }),
  })
