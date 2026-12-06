# Fixture sources

Fixtures are hand-built from the upstream C# Webhook classes (not captured traffic), serialized the way NzbDrone.Common.Serializer.Json does. Values are made-up samples; the key structure and JSON types are what the tests compare.

## radarr/applicationUpdate.json

Built from https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookBase.cs, https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookApplicationUpdatePayload.cs. Serialized as NzbDrone.Common.Serializer.Json does: camelCase names, null values omitted, default values included, enums camelCase except eventType (PascalCase).

## radarr/download.json

Built from https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookBase.cs, https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookImportPayload.cs, https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookMovieFile.cs, https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookMovieFileMediaInfo.cs, https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookGrabbedRelease.cs. Serialized as NzbDrone.Common.Serializer.Json does: camelCase names, null values omitted, default values included, enums camelCase except eventType (PascalCase). Upgrade sample, so deletedFiles is present.

## radarr/grab.json

Built from https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookBase.cs, https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookGrabPayload.cs, https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookMovie.cs, https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookRemoteMovie.cs, https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookRelease.cs, https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookCustomFormatInfo.cs. Serialized as NzbDrone.Common.Serializer.Json does: camelCase names, null values omitted, default values included, enums camelCase except eventType (PascalCase).

## radarr/health.json

Built from https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookBase.cs, https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookHealthPayload.cs. Serialized as NzbDrone.Common.Serializer.Json does: camelCase names, null values omitted, default values included, enums camelCase except eventType (PascalCase).

## radarr/manualInteractionRequired.json

Built from https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookBase.cs, https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookManualInteractionPayload.cs, https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookDownloadClientItem.cs, https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookDownloadStatusMessage.cs. Serialized as NzbDrone.Common.Serializer.Json does: camelCase names, null values omitted, default values included, enums camelCase except eventType (PascalCase).

## radarr/movieAdded.json

Built from https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookBase.cs, https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookAddedPayload.cs. Serialized as NzbDrone.Common.Serializer.Json does: camelCase names, null values omitted, default values included, enums camelCase except eventType (PascalCase).

## radarr/movieDelete.json

Built from https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookBase.cs, https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookMovieDeletePayload.cs. Serialized as NzbDrone.Common.Serializer.Json does: camelCase names, null values omitted, default values included, enums camelCase except eventType (PascalCase).

## radarr/movieFileDelete.json

Built from https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookBase.cs, https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookMovieFileDeletePayload.cs. Serialized as NzbDrone.Common.Serializer.Json does: camelCase names, null values omitted, default values included, enums camelCase except eventType (PascalCase).

## radarr/rename.json

Built from https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookBase.cs, https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookRenamePayload.cs, https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookRenamedMovieFile.cs. Serialized as NzbDrone.Common.Serializer.Json does: camelCase names, null values omitted, default values included, enums camelCase except eventType (PascalCase).

## radarr/test.json

Built from https://github.com/Radarr/Radarr/blob/9deb1d9d5e6db63a3e072b16a21a49554516e47e/src/NzbDrone.Core/Notifications/Webhook/WebhookBase.cs. Serialized as NzbDrone.Common.Serializer.Json does: camelCase names, null values omitted, default values included, enums camelCase except eventType (PascalCase). Exact output of BuildTestPayload with the default (empty) ApplicationUrl.

## sonarr/download.json

Built from https://github.com/Sonarr/Sonarr/blob/03f822c78293981e6e1459fbce59d11476b2107f/src/NzbDrone.Core/Notifications/Webhook/WebhookBase.cs, https://github.com/Sonarr/Sonarr/blob/03f822c78293981e6e1459fbce59d11476b2107f/src/NzbDrone.Core/Notifications/Webhook/WebhookImportPayload.cs, https://github.com/Sonarr/Sonarr/blob/03f822c78293981e6e1459fbce59d11476b2107f/src/NzbDrone.Core/Notifications/Webhook/WebhookEpisodeFile.cs, https://github.com/Sonarr/Sonarr/blob/03f822c78293981e6e1459fbce59d11476b2107f/src/NzbDrone.Core/Notifications/Webhook/WebhookGrabbedRelease.cs. Serialized as NzbDrone.Common.Serializer.Json does: camelCase names, null values omitted, default values included, enums camelCase except eventType (PascalCase). Per-file Download (OnDownload); not an upgrade, so deletedFiles is null and omitted.

## sonarr/downloadImportComplete.json

Built from https://github.com/Sonarr/Sonarr/blob/03f822c78293981e6e1459fbce59d11476b2107f/src/NzbDrone.Core/Notifications/Webhook/WebhookBase.cs, https://github.com/Sonarr/Sonarr/blob/03f822c78293981e6e1459fbce59d11476b2107f/src/NzbDrone.Core/Notifications/Webhook/WebhookImportCompletePayload.cs, https://github.com/Sonarr/Sonarr/blob/03f822c78293981e6e1459fbce59d11476b2107f/src/NzbDrone.Core/Notifications/Webhook/WebhookEpisodeFile.cs. Serialized as NzbDrone.Common.Serializer.Json does: camelCase names, null values omitted, default values included, enums camelCase except eventType (PascalCase). Download sent once per grab by BuildOnImportCompletePayload (OnImportComplete); the one Bazarr reads episodeFiles from.

## sonarr/episodeFileDelete.json

Built from https://github.com/Sonarr/Sonarr/blob/03f822c78293981e6e1459fbce59d11476b2107f/src/NzbDrone.Core/Notifications/Webhook/WebhookBase.cs, https://github.com/Sonarr/Sonarr/blob/03f822c78293981e6e1459fbce59d11476b2107f/src/NzbDrone.Core/Notifications/Webhook/WebhookEpisodeDeletePayload.cs. Serialized as NzbDrone.Common.Serializer.Json does: camelCase names, null values omitted, default values included, enums camelCase except eventType (PascalCase).

## sonarr/grab.json

Built from https://github.com/Sonarr/Sonarr/blob/03f822c78293981e6e1459fbce59d11476b2107f/src/NzbDrone.Core/Notifications/Webhook/WebhookBase.cs, https://github.com/Sonarr/Sonarr/blob/03f822c78293981e6e1459fbce59d11476b2107f/src/NzbDrone.Core/Notifications/Webhook/WebhookGrabPayload.cs, https://github.com/Sonarr/Sonarr/blob/03f822c78293981e6e1459fbce59d11476b2107f/src/NzbDrone.Core/Notifications/Webhook/WebhookSeries.cs, https://github.com/Sonarr/Sonarr/blob/03f822c78293981e6e1459fbce59d11476b2107f/src/NzbDrone.Core/Notifications/Webhook/WebhookEpisode.cs, https://github.com/Sonarr/Sonarr/blob/03f822c78293981e6e1459fbce59d11476b2107f/src/NzbDrone.Core/Notifications/Webhook/WebhookRelease.cs. Serialized as NzbDrone.Common.Serializer.Json does: camelCase names, null values omitted, default values included, enums camelCase except eventType (PascalCase).

## sonarr/manualInteractionRequired.json

Built from https://github.com/Sonarr/Sonarr/blob/03f822c78293981e6e1459fbce59d11476b2107f/src/NzbDrone.Core/Notifications/Webhook/WebhookBase.cs, https://github.com/Sonarr/Sonarr/blob/03f822c78293981e6e1459fbce59d11476b2107f/src/NzbDrone.Core/Notifications/Webhook/WebhookManualInteractionPayload.cs, https://github.com/Sonarr/Sonarr/blob/03f822c78293981e6e1459fbce59d11476b2107f/src/NzbDrone.Core/Notifications/Webhook/WebhookDownloadClientItem.cs, https://github.com/Sonarr/Sonarr/blob/03f822c78293981e6e1459fbce59d11476b2107f/src/NzbDrone.Core/Notifications/Webhook/WebhookDownloadStatusMessage.cs. Serialized as NzbDrone.Common.Serializer.Json does: camelCase names, null values omitted, default values included, enums camelCase except eventType (PascalCase).

## sonarr/rename.json

Built from https://github.com/Sonarr/Sonarr/blob/03f822c78293981e6e1459fbce59d11476b2107f/src/NzbDrone.Core/Notifications/Webhook/WebhookBase.cs, https://github.com/Sonarr/Sonarr/blob/03f822c78293981e6e1459fbce59d11476b2107f/src/NzbDrone.Core/Notifications/Webhook/WebhookRenamePayload.cs, https://github.com/Sonarr/Sonarr/blob/03f822c78293981e6e1459fbce59d11476b2107f/src/NzbDrone.Core/Notifications/Webhook/WebhookRenamedEpisodeFile.cs. Serialized as NzbDrone.Common.Serializer.Json does: camelCase names, null values omitted, default values included, enums camelCase except eventType (PascalCase).

## sonarr/seriesAdd.json

Built from https://github.com/Sonarr/Sonarr/blob/03f822c78293981e6e1459fbce59d11476b2107f/src/NzbDrone.Core/Notifications/Webhook/WebhookBase.cs, https://github.com/Sonarr/Sonarr/blob/03f822c78293981e6e1459fbce59d11476b2107f/src/NzbDrone.Core/Notifications/Webhook/WebhookSeriesAddPayload.cs. Serialized as NzbDrone.Common.Serializer.Json does: camelCase names, null values omitted, default values included, enums camelCase except eventType (PascalCase).

## sonarr/seriesDelete.json

Built from https://github.com/Sonarr/Sonarr/blob/03f822c78293981e6e1459fbce59d11476b2107f/src/NzbDrone.Core/Notifications/Webhook/WebhookBase.cs, https://github.com/Sonarr/Sonarr/blob/03f822c78293981e6e1459fbce59d11476b2107f/src/NzbDrone.Core/Notifications/Webhook/WebhookSeriesDeletePayload.cs. Serialized as NzbDrone.Common.Serializer.Json does: camelCase names, null values omitted, default values included, enums camelCase except eventType (PascalCase).
