CREATE TABLE custom_formats (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL UNIQUE COLLATE NOCASE,
    include_when_renaming BOOLEAN NOT NULL DEFAULT 0,
    specifications TEXT NOT NULL
);
CREATE TABLE quality_definitions (
    quality_id INTEGER PRIMARY KEY,
    min_size REAL NOT NULL,
    preferred_size REAL NOT NULL,
    max_size REAL NOT NULL
);
ALTER TABLE quality_profiles ADD COLUMN format_items TEXT NOT NULL DEFAULT '[]';
ALTER TABLE quality_profiles ADD COLUMN min_format_score INTEGER NOT NULL DEFAULT 0;
ALTER TABLE quality_profiles ADD COLUMN cutoff_format_score INTEGER NOT NULL DEFAULT 0;
-- Default pack; regular expressions adapted from TRaSH Guides.
INSERT INTO custom_formats (name, include_when_renaming, specifications) VALUES ('Repack/Proper', 0, '[{"name":"Proper","implementation":"ReleaseTitleSpecification","negate":false,"required":false,"value":"\\b(proper)\\b"},{"name":"Repack","implementation":"ReleaseTitleSpecification","negate":false,"required":false,"value":"\\b(repack|rerip)\\b"}]');
INSERT INTO custom_formats (name, include_when_renaming, specifications) VALUES ('Repack v2', 0, '[{"name":"Proper v2","implementation":"ReleaseTitleSpecification","negate":false,"required":false,"value":"\\b(proper2)\\b"},{"name":"Repack v2","implementation":"ReleaseTitleSpecification","negate":false,"required":false,"value":"\\b(repack2)\\b"}]');
INSERT INTO custom_formats (name, include_when_renaming, specifications) VALUES ('Repack v3', 0, '[{"name":"Proper v3","implementation":"ReleaseTitleSpecification","negate":false,"required":false,"value":"\\b(proper3)\\b"},{"name":"Repack v3","implementation":"ReleaseTitleSpecification","negate":false,"required":false,"value":"\\b(repack3)\\b"}]');
INSERT INTO custom_formats (name, include_when_renaming, specifications) VALUES ('LQ', 0, '[{"name":"LQ groups","implementation":"ReleaseGroupSpecification","negate":false,"required":false,"value":"^(24xHD|41RGB|4K4U|aXXo|BdC|beAst|C4K|CDDHD|CHD|CHX|CrEwSaDe|d3g|DDR|DNL|EPiC|EuReKA|FaNGDiNG0|FGT|FRDS|FZHD|GalaxyRG|GHD|GPTHD|HDS|HDT|HDTime|HDWinG|iPlanet|JFF|KC|L0SERNIGHT|LAMA|Leffe|MarkII|MeGusta|mHD|mSD|MTeam|MySiLU|NhaNc3|nHD|nikt0|nSD|OFT|PRODJi|PSA|PTNK|RARBG|RDN|SANTi|STUTTERSHIT|SWTYBLZ|TBS|TEKNO3D|TIKO|VIDEOHOLE|WAF|x0r|XLF|YIFY|YTS(\\.(AG|AM|LT|MX))?|Zero00)$"}]');
INSERT INTO custom_formats (name, include_when_renaming, specifications) VALUES ('BR-DISK', 0, '[{"name":"BR-DISK","implementation":"QualityModifierSpecification","negate":false,"required":false,"value":"brdisk"}]');
INSERT INTO custom_formats (name, include_when_renaming, specifications) VALUES ('x265 (HD)', 0, '[{"name":"x265/HEVC","implementation":"ReleaseTitleSpecification","negate":false,"required":true,"value":"[xh][ ._-]?265|\\bHEVC(\\b|\\d)"},{"name":"Not 2160p","implementation":"ResolutionSpecification","negate":true,"required":true,"value":"2160"}]');
INSERT INTO custom_formats (name, include_when_renaming, specifications) VALUES ('AMZN', 0, '[{"name":"AMZN","implementation":"ReleaseTitleSpecification","negate":false,"required":true,"value":"\\b(amzn|amazon(hd)?)\\b"},{"name":"WEBDL","implementation":"SourceSpecification","negate":false,"required":false,"value":"webdl"},{"name":"WEBRIP","implementation":"SourceSpecification","negate":false,"required":false,"value":"webrip"}]');
INSERT INTO custom_formats (name, include_when_renaming, specifications) VALUES ('ATVP', 0, '[{"name":"ATVP","implementation":"ReleaseTitleSpecification","negate":false,"required":true,"value":"\\b(atvp|aptv|Apple TV\\+)\\b"},{"name":"WEBDL","implementation":"SourceSpecification","negate":false,"required":false,"value":"webdl"},{"name":"WEBRIP","implementation":"SourceSpecification","negate":false,"required":false,"value":"webrip"}]');
INSERT INTO custom_formats (name, include_when_renaming, specifications) VALUES ('DSNP', 0, '[{"name":"DSNP","implementation":"ReleaseTitleSpecification","negate":false,"required":true,"value":"\\b(dsnp|dsny|disney|Disney\\+)\\b"},{"name":"WEBDL","implementation":"SourceSpecification","negate":false,"required":false,"value":"webdl"},{"name":"WEBRIP","implementation":"SourceSpecification","negate":false,"required":false,"value":"webrip"}]');
INSERT INTO custom_formats (name, include_when_renaming, specifications) VALUES ('HMAX', 0, '[{"name":"HMAX","implementation":"ReleaseTitleSpecification","negate":false,"required":true,"value":"\\b(hmax|hbom|hbo[ ._-]?max)\\b"},{"name":"WEBDL","implementation":"SourceSpecification","negate":false,"required":false,"value":"webdl"},{"name":"WEBRIP","implementation":"SourceSpecification","negate":false,"required":false,"value":"webrip"}]');
INSERT INTO custom_formats (name, include_when_renaming, specifications) VALUES ('MAX', 0, '[{"name":"MAX","implementation":"ReleaseTitleSpecification","negate":false,"required":true,"value":"\\b(max)\\b(?=[ ._-]web[ ._-]?(dl|rip)?\\b)"},{"name":"WEBDL","implementation":"SourceSpecification","negate":false,"required":false,"value":"webdl"},{"name":"WEBRIP","implementation":"SourceSpecification","negate":false,"required":false,"value":"webrip"}]');
INSERT INTO custom_formats (name, include_when_renaming, specifications) VALUES ('HULU', 0, '[{"name":"HULU","implementation":"ReleaseTitleSpecification","negate":false,"required":true,"value":"\\b(hulu)\\b"},{"name":"WEBDL","implementation":"SourceSpecification","negate":false,"required":false,"value":"webdl"},{"name":"WEBRIP","implementation":"SourceSpecification","negate":false,"required":false,"value":"webrip"}]');
INSERT INTO custom_formats (name, include_when_renaming, specifications) VALUES ('NF', 0, '[{"name":"NF","implementation":"ReleaseTitleSpecification","negate":false,"required":true,"value":"\\b(nf|netflix(u?hd)?)\\b"},{"name":"WEBDL","implementation":"SourceSpecification","negate":false,"required":false,"value":"webdl"},{"name":"WEBRIP","implementation":"SourceSpecification","negate":false,"required":false,"value":"webrip"}]');
INSERT INTO custom_formats (name, include_when_renaming, specifications) VALUES ('PCOK', 0, '[{"name":"PCOK","implementation":"ReleaseTitleSpecification","negate":false,"required":true,"value":"\\b(pcok|peacock)\\b"},{"name":"WEBDL","implementation":"SourceSpecification","negate":false,"required":false,"value":"webdl"},{"name":"WEBRIP","implementation":"SourceSpecification","negate":false,"required":false,"value":"webrip"}]');
INSERT INTO custom_formats (name, include_when_renaming, specifications) VALUES ('PMTP', 0, '[{"name":"PMTP","implementation":"ReleaseTitleSpecification","negate":false,"required":true,"value":"\\b(pmtp|Paramount Plus)\\b"},{"name":"WEBDL","implementation":"SourceSpecification","negate":false,"required":false,"value":"webdl"},{"name":"WEBRIP","implementation":"SourceSpecification","negate":false,"required":false,"value":"webrip"}]');
INSERT INTO custom_formats (name, include_when_renaming, specifications) VALUES ('iT', 0, '[{"name":"iT","implementation":"ReleaseTitleSpecification","negate":false,"required":true,"value":"\\b(it|itunes)\\b(?=[ ._-]web[ ._-]?(dl|rip)?\\b)"},{"name":"WEBDL","implementation":"SourceSpecification","negate":false,"required":false,"value":"webdl"},{"name":"WEBRIP","implementation":"SourceSpecification","negate":false,"required":false,"value":"webrip"}]');
UPDATE quality_profiles SET
    format_items = (
        SELECT json_group_array(json_object('format', id, 'score', CASE name WHEN 'Repack/Proper' THEN 100 WHEN 'Repack v2' THEN 150 WHEN 'Repack v3' THEN 200 WHEN 'LQ' THEN -10000 WHEN 'BR-DISK' THEN -10000 END))
        FROM (SELECT id, name FROM custom_formats WHERE name IN ('Repack/Proper', 'Repack v2', 'Repack v3', 'LQ', 'BR-DISK') ORDER BY id)
    ),
    policy_version = policy_version + 1
WHERE name IN ('Any', 'HD-1080p', 'HD-720p', 'Ultra-HD');
