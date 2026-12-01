/**
 * Canopy Calm Procedural World Composer (Kyoto Zen Garden)
 *
 * Reusable ES module for openDaisugi's unified `coppice web` Canopy view and
 * standalone live preview. Deterministically composes a serene 2.5D Kyoto
 * garden estate from any list of workspaces, conversations, approvals, and
 * rooms, with automatic asset upgrades when Pack A (paths/bridges/karesansui)
 * and Pack B (buildings/lanterns/flora/fences) manifests are present.
 */

export const TILE_W = 64;
export const TILE_H = 32;
export const HALF_W = TILE_W / 2;
export const HALF_H = TILE_H / 2;
export const ELEV_PX = 14;

export function isoToWorld(gx, gy, elev = 0) {
  return {
    x: (gx - gy) * HALF_W,
    y: (gx + gy) * HALF_H - elev * ELEV_PX,
  };
}

export function worldToIso(wx, wy) {
  return {
    gx: (wx / HALF_W + wy / HALF_H) * 0.5,
    gy: (wy / HALF_H - wx / HALF_W) * 0.5,
  };
}

export function mulberry32(seed) {
  let a = (seed >>> 0) || 1;
  return function next() {
    a |= 0;
    a = (a + 0x6d2b79f5) | 0;
    let t = Math.imul(a ^ (a >>> 15), 1 | a);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

export function hashString(str) {
  const s = String(str ?? '');
  let h = 2166136261 >>> 0;
  for (let i = 0; i < s.length; i++) {
    h ^= s.charCodeAt(i);
    h = Math.imul(h, 16777619);
  }
  return h >>> 0;
}

export const SKINS = {
  kyoto: {
    id: 'kyoto',
    label: 'Kyoto Garden',
    shortLabel: 'Kyoto',
    mark: '庭',
    title: 'Kyoto Garden',
    tagline: 'Moss meadow, karesansui sand, koi stream, and hinoki bridges',
  },
  'roman-villa': {
    id: 'roman-villa',
    label: 'Roman Mars Villa',
    shortLabel: 'Roman Villa',
    mark: 'V',
    title: 'Roman Mars Villa',
    tagline: 'Sunlit Tuscan terrace, travertine colonnades, aqueduct canal, and cypress groves',
  },
};

export const ATMOSPHERES = {
  day: {
    id: 'day',
    label: 'Day',
    skyTop: '#d7e4dc',
    skyMid: '#e6ece4',
    skyBot: '#f0efe5',
    romanSkyTop: '#d4e2e6',
    romanSkyMid: '#e6eae3',
    romanSkyBot: '#f3ecdc',
    mistColor: 'rgba(244, 246, 238, 0.22)',
    romanMistColor: 'rgba(242, 232, 212, 0.28)',
    washTint: null,
    spriteFilter: 'none',
    waterTint: 'rgba(46, 152, 146, 0.14)',
    waterShimmer: 'rgba(235, 252, 248, 0.45)',
    cliffL: '#7a7e72',
    cliffR: '#5a5e54',
    cliffTopLip: '#6b804e',
    romanCliffL: '#c7b08e',
    romanCliffR: '#9d8566',
    romanCliffTopLip: '#dfd0b4',
    shadowAlpha: 0.24,
    lanternGlow: 0.16,
    lanternColor: 'rgba(255, 206, 128, 0.28)',
    labelBg: 'rgba(252, 249, 242, 0.93)',
    labelText: '#1e2621',
    labelSub: '#56645a',
    labelBorder: 'rgba(104, 88, 66, 0.28)',
    accent: '#b65132',
    teal: '#187872',
    petalColors: ['#c84b38', '#d97856', '#f2cad0', '#dfa646'],
    romanPetalColors: ['#e6d5a2', '#d4b472', '#c88c5c', '#dce4c2'],
    uiTheme: 'day',
  },
  golden: {
    id: 'golden',
    label: 'Golden Hour',
    skyTop: '#dfa97c',
    skyMid: '#ecc79a',
    skyBot: '#f4dcc0',
    romanSkyTop: '#de9d6e',
    romanSkyMid: '#efc18e',
    romanSkyBot: '#f7dfbc',
    mistColor: 'rgba(252, 212, 154, 0.26)',
    romanMistColor: 'rgba(254, 214, 156, 0.30)',
    washTint: 'rgba(235, 138, 52, 0.18)',
    multiplyTint: 'rgba(255, 224, 178, 0.22)',
    spriteFilter: 'none',
    waterTint: 'rgba(232, 152, 86, 0.20)',
    waterShimmer: 'rgba(255, 234, 182, 0.58)',
    cliffL: '#8a7c68',
    cliffR: '#685b4a',
    cliffTopLip: '#8d8c56',
    romanCliffL: '#cfa87e',
    romanCliffR: '#a47e58',
    romanCliffTopLip: '#e4c79c',
    shadowAlpha: 0.30,
    lanternGlow: 0.62,
    lanternColor: 'rgba(255, 186, 86, 0.52)',
    labelBg: 'rgba(253, 245, 231, 0.94)',
    labelText: '#2c1f14',
    labelSub: '#6d543c',
    labelBorder: 'rgba(162, 92, 46, 0.34)',
    accent: '#c45c2c',
    teal: '#23766e',
    petalColors: ['#d95638', '#e88b44', '#f7c598', '#f2d388'],
    romanPetalColors: ['#f4cf8e', '#e8ad64', '#f8e2b2', '#d9985a'],
    uiTheme: 'golden',
  },
  night: {
    id: 'night',
    label: 'Lantern Night',
    skyTop: '#0d161d',
    skyMid: '#13222c',
    skyBot: '#1b303c',
    romanSkyTop: '#0d1622',
    romanSkyMid: '#142334',
    romanSkyBot: '#1d3246',
    mistColor: 'rgba(26, 62, 76, 0.24)',
    romanMistColor: 'rgba(28, 58, 82, 0.26)',
    washTint: 'rgba(10, 22, 36, 0.44)',
    multiplyTint: 'rgba(98, 128, 162, 0.56)',
    spriteFilter: 'none',
    waterTint: 'rgba(24, 118, 126, 0.28)',
    waterShimmer: 'rgba(116, 228, 218, 0.44)',
    cliffL: '#303c45',
    cliffR: '#1f2830',
    cliffTopLip: '#3d5248',
    romanCliffL: '#4a4e58',
    romanCliffR: '#333742',
    romanCliffTopLip: '#626266',
    shadowAlpha: 0.46,
    lanternGlow: 1.0,
    lanternColor: 'rgba(255, 184, 78, 0.78)',
    labelBg: 'rgba(17, 27, 34, 0.93)',
    labelText: '#f3efe6',
    labelSub: '#9ab0ad',
    labelBorder: 'rgba(232, 168, 92, 0.36)',
    accent: '#e8a454',
    teal: '#42d4bc',
    petalColors: ['#f3b778', '#d97e6a', '#f6d7b0', '#7ad8c8'],
    romanPetalColors: ['#f6cf8a', '#e8b66c', '#92d8cc', '#f2dfc0'],
    uiTheme: 'night',
  },
};

export const DEFAULT_SAMPLE_INPUT = {
  rooms: [
    {
      id: 'willow-room',
      name: 'Willow Room',
      subtitle: 'Central Tea Pavilion & Garden Commons',
      kind: 'room',
      role: 'Central gathering pavilion overlooking the koi bend',
      status: 'calm',
      members: 4,
      notes: 'Shared table for morning standups, design reviews, and calm handoffs.',
    },
  ],
  workspaces: [
    {
      id: 'ws-opendaisugi',
      name: 'openDaisugi',
      category: 'platform',
      spriteHint: 'k01',
      branch: 'main',
      status: 'active',
      summary: 'Local-first coppice runtime, session bridge, and unified Canopy compositor.',
      activeAgents: 2,
      filesChanged: 6,
    },
    {
      id: 'ws-pando',
      name: 'Pando Vault',
      category: 'knowledge',
      spriteHint: 'k02',
      branch: 'feat/root-graph',
      status: 'active',
      summary: 'Shared memory forest, semantic lineage index, and cedar conservatory.',
      activeAgents: 1,
      filesChanged: 3,
    },
    {
      id: 'ws-frontend',
      name: 'Web Frontend',
      category: 'apps',
      spriteHint: 'k03',
      branch: 'release/v2.4',
      status: 'calm',
      summary: 'Interactive browser workbench, responsive views, and client bundle.',
      activeAgents: 1,
      filesChanged: 0,
    },
    {
      id: 'ws-docs',
      name: 'Docs & Specs',
      category: 'docs',
      spriteHint: 'k04',
      branch: 'main',
      status: 'calm',
      summary: 'Architecture records, protocol specs, and contributor guides.',
      activeAgents: 1,
      filesChanged: 2,
    },
    {
      id: 'ws-atelier',
      name: 'Craft Foundry',
      category: 'craft',
      spriteHint: 'k05',
      branch: 'art/kyoto-pack',
      status: 'building',
      summary: 'Hardware enclosures, CAD fixtures, and Kyoto isometric art pipelines.',
      activeAgents: 2,
      filesChanged: 9,
    },
    {
      id: 'ws-sanctuary',
      name: 'Sanctuary Onsen',
      category: 'sanctuary',
      spriteHint: 'k06',
      branch: 'main',
      status: 'calm',
      summary: 'Encrypted family backups, offline keys, and household restoration tools.',
      activeAgents: 0,
      filesChanged: 0,
    },
  ],
  conversations: [
    {
      id: 'conv-composer',
      title: 'Kyoto World Composer',
      workspaceId: 'ws-opendaisugi',
      agent: 'Composer Lead',
      state: 'working',
      summary: 'Routing stepping-stone paths, arched hinoki bridges, and perimeter groves.',
      updatedAt: 'just now',
    },
    {
      id: 'conv-artpack',
      title: 'Pack A & B Sprite Polish',
      workspaceId: 'ws-atelier',
      agent: 'Artisan',
      state: 'working',
      summary: 'Rendering karesansui gravel tiles, toro lanterns, and bamboo fencing.',
      updatedAt: '2m ago',
    },
    {
      id: 'conv-pando-sync',
      title: 'Root Index Compaction',
      workspaceId: 'ws-pando',
      agent: 'Archivist',
      state: 'waiting',
      summary: 'Verified incremental snapshots across 14 local notebooks.',
      updatedAt: '8m ago',
    },
    {
      id: 'conv-willow-tea',
      title: 'Evening Design Review',
      roomId: 'willow-room',
      agent: 'Steward',
      state: 'calm',
      summary: 'Reviewing Golden Hour lighting and mobile touch ergonomics.',
      updatedAt: '12m ago',
    },
    {
      id: 'conv-lab-bench',
      title: 'Optical & Thermal Bench',
      workspaceId: 'ws-atelier',
      agent: 'Lab Scientist',
      state: 'working',
      summary: 'Checking 480nm flux, prism refraction, and enclosure thermal bounds.',
      updatedAt: '4m ago',
    },
  ],
  approvals: [
    {
      id: 'appr-1',
      workspaceId: 'ws-opendaisugi',
      title: 'Approve coppice web bundle',
      detail: 'Merge world_composer.js into unified Canopy web renderer.',
      priority: 'normal',
    },
    {
      id: 'appr-2',
      workspaceId: 'ws-atelier',
      title: 'Promote Kyoto Art Pack v1',
      detail: 'Enable Pack A stepping stones and Pack B lanterns as default Kyoto skin.',
      priority: 'normal',
    },
  ],
};

// Base asset catalogue (always available offline in preview/assets/base)
const BASE_TERRAIN_IDS = [
  'meadow_a',
  'meadow_b',
  'plaza',
  'water',
  'meadow_terrace',
  'parcel_survey',
  'grove_trees',
  'grove_small',
  'grove_cypress',
];

const BASE_BUILDING_IDS = ['k01', 'k02', 'k03', 'k04', 'k05', 'k06'];

const BASE_BIOME_SPECS = {
  rock_mossy_outcrop: { baseW: 82, anchorRatioX: 0.498, anchorRatioY: 0.842, layer: 'prop' },
  rock_garden_stones: { baseW: 60, anchorRatioX: 0.5, anchorRatioY: 0.851, layer: 'prop' },
  path_flagstone_a: { baseW: 62, anchorRatioX: 0.5, anchorRatioY: 0.56, layer: 'ground' },
  path_flagstone_b: { baseW: 58, anchorRatioX: 0.5, anchorRatioY: 0.54, layer: 'ground' },
  meadow_grass_tuft: { baseW: 44, anchorRatioX: 0.498, anchorRatioY: 0.754, layer: 'ground' },
  moss_cushion_patch: { baseW: 56, anchorRatioX: 0.5, anchorRatioY: 0.796, layer: 'ground' },
  wildflowers_lavender: { baseW: 42, anchorRatioX: 0.498, anchorRatioY: 0.755, layer: 'ground' },
  wildflowers_warm: { baseW: 42, anchorRatioX: 0.498, anchorRatioY: 0.774, layer: 'ground' },
  roman_low_wall_lantern: { baseW: 48, anchorRatioX: 0.498, anchorRatioY: 0.828, layer: 'prop' },
};

const BASE_TREE_SPECS = {
  tree_red_maple: { baseW: 112, anchorRatioX: 0.5, anchorRatioY: 0.895 },
  tree_stone_pine: { baseW: 108, anchorRatioX: 0.5, anchorRatioY: 0.895 },
  tree_courtyard_oak: { baseW: 110, anchorRatioX: 0.5, anchorRatioY: 0.895 },
  tree_weeping_willow: { baseW: 122, anchorRatioX: 0.5, anchorRatioY: 0.895 },
  tree_autumn_maple_gold: { baseW: 108, anchorRatioX: 0.5, anchorRatioY: 0.895 },
};

function loadImage(url) {
  return new Promise((resolve) => {
    const img = new Image();
    img.decoding = 'async';
    img.onload = () => resolve(img);
    img.onerror = () => resolve(null);
    img.src = url;
  });
}

async function fetchJsonSafe(url) {
  try {
    const res = await fetch(url, { credentials: 'same-origin' });
    if (!res.ok) return null;
    return await res.json();
  } catch {
    return null;
  }
}

function extractManifestEntries(manifest) {
  if (!manifest || typeof manifest !== 'object') return [];
  const candidates =
    manifest.assets ||
    manifest.sprites ||
    manifest.tiles ||
    manifest.items ||
    manifest.entries ||
    manifest.byId;
  if (Array.isArray(candidates)) return candidates;
  if (candidates && typeof candidates === 'object') {
    return Object.entries(candidates).map(([key, val]) =>
      typeof val === 'string'
        ? { id: key, file: val }
        : { id: val.id || key, ...val }
    );
  }
  return [];
}

function resolvePackFileUrl(packBaseUrl, entry, defaultSubdirs) {
  const raw =
    entry.webpRelativePath ||
    entry.webpPath ||
    entry.webpFile ||
    entry.relativePath ||
    entry.path ||
    entry.url ||
    entry.file;
  if (!raw) return [];
  const cleaned = String(raw).replace(/^\.\//, '').replace(/^\//, '');
  const urls = [];
  if (cleaned.startsWith('http://') || cleaned.startsWith('https://')) {
    urls.push(cleaned);
  } else {
    urls.push(`${packBaseUrl}/${cleaned}`);
    if (!cleaned.includes('/')) {
      for (const sub of defaultSubdirs) {
        urls.push(`${packBaseUrl}/${sub}/${cleaned}`);
      }
    }
  }
  return urls;
}

/**
 * Loads base Kyoto assets plus any available Pack A (pack_paths) and
 * Pack B (pack_flora_props) manifests, exposing semantic resolvers with
 * automatic fallback to base assets.
 */
export async function loadGardenAssets(options = {}) {
  const baseUrl = (options.baseUrl || '/skins/kyoto-garden').replace(/\/$/, '');
  const floraBaseUrl = (options.floraBaseUrl || `${baseUrl}/base_flora`).replace(/\/$/, '');
  const packPathsUrl = (options.packPathsUrl || `${baseUrl}/pack_paths`).replace(/\/$/, '');
  const packFloraUrl = (options.packFloraUrl || `${baseUrl}/pack_flora_props`).replace(/\/$/, '');
  const romanVillaUrl = (options.romanVillaUrl || '/skins/roman-villa').replace(/\/$/, '');

  const registry = {
    terrain: new Map(),
    buildings: new Map(),
    biome: new Map(),
    trees: new Map(),
    packPaths: new Map(),
    packFlora: new Map(),
    romanVilla: new Map(),
    all: new Map(),
    status: {
      baseCount: 0,
      packPathsLoaded: false,
      packPathsCount: 0,
      packFloraLoaded: false,
      packFloraCount: 0,
      romanVillaLoaded: false,
      romanVillaCount: 0,
    },
    get(id) {
      return (
        this.packPaths.get(id) ||
        this.packFlora.get(id) ||
        this.all.get(id) ||
        null
      );
    },
    findByPrefix(prefixes) {
      const list = Array.isArray(prefixes) ? prefixes : [prefixes];
      const matches = [];
      for (const [id, item] of this.packPaths.entries()) {
        if (list.some((p) => id === p || id.startsWith(p) || id.includes(p))) {
          matches.push(item);
        }
      }
      for (const [id, item] of this.packFlora.entries()) {
        if (list.some((p) => id === p || id.startsWith(p) || id.includes(p))) {
          matches.push(item);
        }
      }
      return matches;
    },
    pickSemantic(preferredIds, preferredPrefixes, fallbackIds = []) {
      for (const id of preferredIds) {
        const hit = this.packPaths.get(id) || this.packFlora.get(id);
        if (hit && hit.img) return hit;
      }
      if (preferredPrefixes && preferredPrefixes.length) {
        const found = this.findByPrefix(preferredPrefixes).filter((x) => x.img);
        if (found.length) return found[0];
      }
      for (const id of fallbackIds) {
        const hit = this.all.get(id);
        if (hit && hit.img) return hit;
      }
      return null;
    },
  };

  // Load base manifests + images in parallel
  const [skinJson, terrainJson, biomeJson, treesJson] = await Promise.all([
    fetchJsonSafe(`${baseUrl}/skin.json`),
    fetchJsonSafe(`${baseUrl}/terrain/terrain.json`),
    fetchJsonSafe(`${floraBaseUrl}/biome/biome.json`),
    fetchJsonSafe(`${floraBaseUrl}/trees.json`),
  ]);

  const tasks = [];

  for (const id of BASE_TERRAIN_IDS) {
    const meta = (terrainJson && terrainJson.byId && terrainJson.byId[id]) || {
      width: 256,
      height: id === 'meadow_terrace' ? 148 : 128,
      anchorX: 128,
      anchorY: 64,
      anchorRatioX: 0.5,
      anchorRatioY: 0.5,
    };
    tasks.push(
      loadImage(`${baseUrl}/terrain/${id}.webp`).then((img) => {
        if (!img) return;
        const item = {
          id,
          source: 'base',
          kind: meta.category || 'ground',
          img,
          width: meta.width || img.naturalWidth,
          height: meta.height || img.naturalHeight,
          anchorRatioX: meta.anchorRatioX ?? 0.5,
          anchorRatioY: meta.anchorRatioY ?? 0.5,
          baseW: id.startsWith('grove_') ? 114 : TILE_W + 1.6,
        };
        registry.terrain.set(id, item);
        registry.all.set(id, item);
        registry.status.baseCount++;
      })
    );
  }

  const skinSprites = (skinJson && skinJson.assets && skinJson.assets.sprites) || [];
  for (const id of BASE_BUILDING_IDS) {
    const meta = skinSprites.find((s) => s.id === id) || {
      width: 512,
      height: 500,
      anchorRatioX: 0.5,
      anchorRatioY: 0.883,
      label: id,
    };
    tasks.push(
      loadImage(`${baseUrl}/sprites/${id}.webp`).then((img) => {
        if (!img) return;
        const item = {
          id,
          source: 'base',
          kind: 'building',
          label: meta.label || id,
          slug: meta.slug || id,
          img,
          width: meta.width || img.naturalWidth,
          height: meta.height || img.naturalHeight,
          anchorRatioX: meta.anchorRatioX ?? 0.5,
          anchorRatioY: meta.anchorRatioY ?? 0.883,
          baseW: 194,
        };
        registry.buildings.set(id, item);
        registry.all.set(id, item);
        registry.status.baseCount++;
      })
    );
  }

  for (const [id, spec] of Object.entries(BASE_BIOME_SPECS)) {
    const meta = (biomeJson && biomeJson.sprites && biomeJson.sprites[id]) || {};
    tasks.push(
      loadImage(`${floraBaseUrl}/biome/${id}.webp`).then((img) => {
        if (!img) return;
        const item = {
          id,
          source: 'base',
          kind: spec.layer,
          img,
          width: meta.width || img.naturalWidth,
          height: meta.height || img.naturalHeight,
          anchorRatioX: meta.anchorRatioX ?? spec.anchorRatioX,
          anchorRatioY: meta.anchorRatioY ?? spec.anchorRatioY,
          baseW: spec.baseW,
        };
        registry.biome.set(id, item);
        registry.all.set(id, item);
        registry.status.baseCount++;
      })
    );
  }

  for (const [id, spec] of Object.entries(BASE_TREE_SPECS)) {
    const meta = (treesJson && treesJson.trees && treesJson.trees[id]) || {};
    tasks.push(
      loadImage(`${floraBaseUrl}/${id}.webp`).then((img) => {
        if (!img) return;
        const item = {
          id,
          source: 'base',
          kind: 'tree',
          img,
          width: meta.width || img.naturalWidth,
          height: meta.height || img.naturalHeight,
          anchorRatioX: meta.anchorRatioX ?? spec.anchorRatioX,
          anchorRatioY: meta.anchorRatioY ?? spec.anchorRatioY,
          baseW: spec.baseW,
        };
        registry.trees.set(id, item);
        registry.all.set(id, item);
        registry.status.baseCount++;
      })
    );
  }

  // Probe Pack A (pack_paths), Pack B (pack_flora_props), and Roman Villa manifests dynamically
  const [packPathsManifest, packFloraManifest, romanVillaManifest] = await Promise.all([
    fetchJsonSafe(`${packPathsUrl}/manifest.json`),
    fetchJsonSafe(`${packFloraUrl}/manifest.json`),
    fetchJsonSafe(`${romanVillaUrl}/manifest.json`),
  ]);

  async function ingestRomanVilla(manifest, packUrl) {
    const entries = extractManifestEntries(manifest);
    if (!entries.length) return 0;
    let loaded = 0;
    await Promise.all(
      entries.map(async (entry) => {
        const id = entry.id || entry.slug || entry.name;
        if (!id) return;
        const urls = resolvePackFileUrl(packUrl, entry, ['sprites', 'terrain', 'biome']);
        let img = null;
        for (const u of urls) {
          img = await loadImage(u);
          if (img) break;
        }
        if (!img) return;
        const w = entry.width || img.naturalWidth || 256;
        const h = entry.height || img.naturalHeight || 256;
        const item = {
          id,
          source: 'roman_villa',
          kind: entry.category || 'prop',
          label: entry.label || id,
          slug: entry.slug || id,
          img,
          width: w,
          height: h,
          anchorRatioX: entry.anchorRatioX ?? 0.5,
          anchorRatioY: entry.anchorRatioY ?? 0.84,
          baseW: entry.baseW || (entry.category === 'building' ? 196 : 68),
          meta: entry,
        };
        registry.romanVilla.set(id, item);
        loaded++;
      })
    );
    return loaded;
  }

  async function ingestPack(manifest, packUrl, targetMap, packName, subdirs) {
    const entries = extractManifestEntries(manifest);
    if (!entries.length) return 0;
    let loaded = 0;
    await Promise.all(
      entries.map(async (entry) => {
        const id = entry.id || entry.slug || entry.name;
        if (!id) return;
        const urls = resolvePackFileUrl(packUrl, entry, subdirs);
        let img = null;
        for (const u of urls) {
          img = await loadImage(u);
          if (img) break;
        }
        if (!img) return;
        const w = entry.width || img.naturalWidth || 256;
        const h = entry.height || img.naturalHeight || 128;
        const anchorRatioX =
          entry.anchorRatioX ?? (entry.anchorX != null ? entry.anchorX / w : 0.5);
        const anchorRatioY =
          entry.anchorRatioY ??
          (entry.anchorY != null
            ? entry.anchorY / h
            : id.startsWith('sand_') || id.startsWith('path_') || id.startsWith('pond_') || id.startsWith('stream_')
              ? 0.5
              : 0.86);
        const isBankEdge = entry.category === 'bank' || id.startsWith('stream_bank_');
        const isVisitorSprite = entry.category === 'visitor' || id.startsWith('visitor_');
        const isGroundTile =
          !isBankEdge &&
          !isVisitorSprite &&
          (entry.category === 'ground' ||
            entry.category === 'terrain' ||
            entry.category === 'path' ||
            entry.category === 'water' ||
            id.startsWith('sand_') ||
            id.startsWith('path_') ||
            id.startsWith('pond_') ||
            id.startsWith('stream_'));
        const isBridge = id.startsWith('bridge_') || entry.category === 'bridge';
        const isBuilding =
          entry.category === 'building' ||
          entry.category === 'pavilion' ||
          id.includes('pavilion') ||
          id.includes('teahouse') ||
          id.includes('willow_room') ||
          id.includes('shrine') ||
          id.includes('pagoda');
        const isTree =
          !isVisitorSprite &&
          (entry.category === 'tree' ||
            entry.category === 'flora' ||
            id.includes('bamboo') ||
            id.includes('sakura') ||
            id.includes('maple') ||
            id.includes('pine') ||
            id.includes('willow'));

        let baseW = entry.baseW || 68;
        if (isBankEdge) baseW = entry.baseW || 42;
        else if (isVisitorSprite) baseW = entry.baseW || 24;
        else if (isGroundTile) baseW = TILE_W + 1.8;
        else if (id === 'bridge_arch_nw_se' || id === 'bridge_arch_ne_sw') baseW = 148;
        else if (id === 'water_stepping_stones') baseW = 132;
        else if (id === 'zen_boulder_cluster') baseW = 92;
        else if (isBridge) baseW = 144;
        else if (isBuilding) baseW = 196;
        else if (id === 'flora_bamboo_grove') baseW = 92;
        else if (id === 'flora_sakura_blossom') baseW = 118;
        else if (id === 'flora_azalea_moss_cluster') baseW = 58;
        else if (id === 'prop_toro_lantern') baseW = 38;
        else if (id === 'prop_tsukubai_basin') baseW = 44;
        else if (id === 'prop_wooden_bench') baseW = 52;
        else if (id === 'prop_torii_cedar_gate') baseW = 68;
        else if (id === 'prop_stone_bridge_post') baseW = 42;
        else if (id.includes('fence')) baseW = 64;
        else if (isTree) baseW = id.includes('azalea') || id.includes('moss') ? 58 : 114;
        else if (id.includes('lantern')) baseW = 40;

        // Center multi-tile span props cleanly on their bridge/stream midpoint
        let finalAnchorX = anchorRatioX;
        let finalAnchorY = anchorRatioY;
        if (id === 'bridge_arch_nw_se' || id === 'bridge_arch_ne_sw') {
          finalAnchorX = 0.5;
          finalAnchorY = 0.58;
        } else if (id === 'water_stepping_stones') {
          finalAnchorX = 0.5;
          finalAnchorY = 0.54;
        } else if (id === 'zen_boulder_cluster') {
          finalAnchorX = 0.5;
          finalAnchorY = 0.72;
        }

        const item = {
          id,
          source: packName,
          kind: entry.category || (isGroundTile ? 'ground' : isBridge ? 'bridge' : isBuilding ? 'building' : 'prop'),
          label: entry.label || id,
          img,
          width: w,
          height: h,
          anchorRatioX: finalAnchorX,
          anchorRatioY: finalAnchorY,
          baseW,
          meta: entry,
        };
        targetMap.set(id, item);
        registry.all.set(id, item);
        loaded++;
      })
    );
    return loaded;
  }

  tasks.push(
    ingestPack(packPathsManifest, packPathsUrl, registry.packPaths, 'pack_paths', ['assets', 'tiles', 'sprites']).then(
      (n) => {
        registry.status.packPathsLoaded = n > 0;
        registry.status.packPathsCount = n;
      }
    ),
    ingestPack(packFloraManifest, packFloraUrl, registry.packFlora, 'pack_flora_props', ['sprites', 'assets', 'props']).then(
      (n) => {
        registry.status.packFloraLoaded = n > 0;
        registry.status.packFloraCount = n;
      }
    ),
    ingestRomanVilla(romanVillaManifest, romanVillaUrl).then((n) => {
      registry.status.romanVillaLoaded = n > 0;
      registry.status.romanVillaCount = n;
    })
  );

  await Promise.all(tasks);
  return registry;
}

function keyOf(gx, gy) {
  return `${gx},${gy}`;
}

const MOTION_DIRS4 = [
  [1, 0],
  [-1, 0],
  [0, 1],
  [0, -1],
];

/**
 * Samples continuous ground & bridge-arch elevation at any world grid coordinate (gx, gy).
 * Returns `{ elev, onBridge, bridgeT }` so characters smoothly climb arched footbridges
 * and stay planted on flat stone paths and courtyard decks.
 */
export function sampleGroundElevation(world, gx, gy) {
  if (!world) return { elev: 0, onBridge: null, bridgeT: 0 };

  if (Array.isArray(world.bridges)) {
    for (const br of world.bridges) {
      const isAxisX = br.axis === 'x';
      const u = isAxisX ? gx - br.centerGx : gy - br.centerGy;
      const w = isAxisX ? Math.abs(gy - br.centerGy) : Math.abs(gx - br.centerGx);
      const halfSpan = (Math.max(1, br.length || 1) + 0.16) * 0.5;
      if (w <= 0.6 && Math.abs(u) <= halfSpan) {
        const t = Math.max(0, Math.min(1, (u + halfSpan) / (2 * halfSpan)));
        if (br.style === 'stepping_stones') {
          return { elev: 0.08, onBridge: br, bridgeT: t };
        }
        const archElev = Math.sin(t * Math.PI) * 0.86;
        return { elev: archElev, onBridge: br, bridgeT: t };
      }
    }
  }

  const tile = world.tiles && world.tiles.get(keyOf(Math.round(gx), Math.round(gy)));
  return { elev: tile ? Number(tile.elev || 0) : 0, onBridge: null, bridgeT: 0 };
}

/**
 * Returns 4-cardinal walkable neighbor cells from (gx, gy), strictly enforcing
 * bridge axis alignment so characters enter/exit bridges through abutments and
 * never step sideways through railings or into canals.
 */
export function getMotionNeighbors(motionGrid, gx, gy) {
  if (!motionGrid || !motionGrid.cells) return [];
  const cur = motionGrid.cells.get(keyOf(gx, gy));
  if (!cur || !cur.walkable) return [];
  const out = [];
  for (const [dx, dy] of MOTION_DIRS4) {
    if (cur.surface === 'bridge') {
      if (cur.bridgeAxis === 'x' && dy !== 0) continue;
      if (cur.bridgeAxis === 'y' && dx !== 0) continue;
    }
    const nb = motionGrid.cells.get(keyOf(gx + dx, gy + dy));
    if (!nb || !nb.walkable) continue;
    if (nb.surface === 'bridge') {
      if (nb.bridgeAxis === 'x' && dy !== 0) continue;
      if (nb.bridgeAxis === 'y' && dx !== 0) continue;
    }
    out.push(nb);
  }
  return out;
}

/**
 * Deterministic 2D tile walkability & motion grid derived directly from the
 * composed garden geometry:
 * - WALKABLE: stone paths, arched/stepping bridges, open courtyard/engawa tiles
 * - BLOCKED: water/canals, pavilion footprints, walls/fences, boulders, lanterns,
 *   trees, cliff edges, and off-path lawn
 */
export function buildMotionGrid(world) {
  const cells = new Map();
  const bridgeByKey = new Map();
  const bridges = Array.isArray(world.bridges) ? world.bridges : [];
  for (const br of bridges) {
    for (const st of br.spanTiles || []) {
      bridgeByKey.set(keyOf(st.gx, st.gy), br);
    }
  }

  const pavilions = Array.isArray(world.pavilions) ? world.pavilions : [];
  const doorTileKeys = new Set();
  for (const pav of pavilions) {
    if (pav.doorTile) {
      doorTileKeys.add(keyOf(Math.round(pav.doorTile.gx), Math.round(pav.doorTile.gy)));
    }
  }
  if (world.hubTile) {
    doorTileKeys.add(keyOf(Math.round(world.hubTile.gx), Math.round(world.hubTile.gy)));
  }

  const buildingKeys = new Set();
  for (const pav of pavilions) {
    const cx = Math.round(pav.gx);
    const cy = Math.round(pav.gy);
    for (let dx = -1; dx <= 1; dx++) {
      for (let dy = -1; dy <= 1; dy++) {
        buildingKeys.add(keyOf(cx + dx, cy + dy));
      }
    }
  }

  const propReasonByKey = new Map();
  for (const prop of world.props || []) {
    const k = keyOf(Math.round(prop.gx), Math.round(prop.gy));
    let reason = 'prop';
    if (prop.kind === 'bamboo_fence') reason = 'wall';
    else if (prop.kind === 'zen_boulder' || prop.kind === 'river_boulder') reason = 'rock';
    propReasonByKey.set(k, reason);
  }

  const treeKeys = new Set();
  for (const tr of world.trees || []) {
    treeKeys.add(keyOf(Math.round(tr.gx), Math.round(tr.gy)));
  }

  let blockedWater = 0;
  let blockedBuilding = 0;
  let blockedObstacle = 0;
  let blockedLawn = 0;
  let walkableCount = 0;
  let bridgeCount = 0;

  for (const tile of world.tiles.values()) {
    const k = keyOf(tile.gx, tile.gy);
    const br = bridgeByKey.get(k) || null;
    let walkable = false;
    let surface = 'blocked';
    let reason = null;
    let cost = Infinity;
    let elev = Number(tile.elev || 0);

    if (br) {
      walkable = true;
      surface = 'bridge';
      cost = 1.0;
      elev = sampleGroundElevation(world, tile.gx, tile.gy).elev;
      walkableCount++;
      bridgeCount++;
    } else if (tile.type === 'water') {
      reason = 'water';
      blockedWater++;
    } else if (buildingKeys.has(k)) {
      reason = 'building';
      blockedBuilding++;
    } else if (propReasonByKey.has(k)) {
      reason = propReasonByKey.get(k);
      blockedObstacle++;
    } else if (treeKeys.has(k)) {
      reason = 'tree';
      blockedObstacle++;
    } else if (tile.isPath || doorTileKeys.has(k)) {
      walkable = true;
      surface = 'path';
      cost = 0.7;
      walkableCount++;
    } else if (tile.type === 'sand') {
      walkable = true;
      surface = 'courtyard';
      cost = 0.92;
      walkableCount++;
    } else if (tile.isEdge) {
      reason = 'edge';
      blockedObstacle++;
    } else {
      reason = 'lawn';
      blockedLawn++;
    }

    cells.set(k, {
      gx: tile.gx,
      gy: tile.gy,
      key: k,
      walkable,
      reachable: false,
      surface,
      reason,
      cost,
      elev,
      bridgeId: br ? br.id : null,
      bridgeAxis: br ? br.axis : null,
    });
  }

  // Resolve a pavilion's walkable threshold tile strictly outside its 3x3 building footprint
  function resolveClearThreshold(pav) {
    if (!pav) return null;
    if (pav.doorTile) {
      const exact = cells.get(keyOf(Math.round(pav.doorTile.gx), Math.round(pav.doorTile.gy)));
      if (exact && exact.walkable) return exact;
      // Step 1 tile further outward from pavilion center along the door direction (e.g. Willow Room front stairs)
      const dx = Math.sign(pav.doorTile.gx - pav.gx);
      const dy = Math.sign(pav.doorTile.gy - pav.gy);
      if (dx !== 0 || dy !== 0) {
        const stepped = cells.get(keyOf(Math.round(pav.doorTile.gx + dx), Math.round(pav.doorTile.gy + dy)));
        if (stepped && stepped.walkable) return stepped;
      }
    }
    // Fallback: closest walkable cell around the 3x3 perimeter
    let best = null;
    let bestD = Infinity;
    for (const c of cells.values()) {
      if (!c.walkable) continue;
      const d = Math.hypot(c.gx - pav.gx, c.gy - pav.gy);
      if (d < bestD) {
        bestD = d;
        best = c;
      }
    }
    return best;
  }

  // BFS from hubTile (or first walkable threshold) so every destination & spawn is guaranteed connected
  let hubKey = null;
  if (world.hubTile) {
    const candidate = cells.get(keyOf(world.hubTile.gx, world.hubTile.gy));
    if (candidate && candidate.walkable) hubKey = candidate.key;
  }
  if (!hubKey) {
    for (const pav of pavilions) {
      const c = resolveClearThreshold(pav);
      if (c && c.walkable) {
        hubKey = c.key;
        break;
      }
    }
  }
  if (!hubKey) {
    for (const c of cells.values()) {
      if (c.walkable) {
        hubKey = c.key;
        break;
      }
    }
  }

  const gridRef = { cells };
  const walkableCells = [];
  if (hubKey) {
    const startCell = cells.get(hubKey);
    startCell.reachable = true;
    const queue = [startCell];
    let head = 0;
    while (head < queue.length) {
      const cur = queue[head++];
      walkableCells.push(cur);
      for (const nb of getMotionNeighbors(gridRef, cur.gx, cur.gy)) {
        if (!nb.reachable) {
          nb.reachable = true;
          queue.push(nb);
        }
      }
    }
  }

  // Build real garden destination POIs (pavilions, teahouse, bridge overlooks, lanterns, pond views)
  const destinations = [];
  const seenDestKeys = new Set();
  const addDest = (id, kind, label, gx, gy, extra = {}) => {
    const k = keyOf(gx, gy);
    const c = cells.get(k);
    if (!c || !c.walkable || !c.reachable || seenDestKeys.has(k)) return;
    seenDestKeys.add(k);
    destinations.push({ id, kind, label, gx, gy, key: k, ...extra });
  };

  for (const pav of pavilions) {
    const thresh = resolveClearThreshold(pav);
    if (thresh) {
      addDest(
        `poi-pav-${pav.id}`,
        pav.isHero ? 'teahouse' : pav.kind === 'room' ? 'room' : 'pavilion',
        pav.name,
        thresh.gx,
        thresh.gy,
        { pavilionId: pav.id }
      );
    }
  }

  for (const br of bridges) {
    (br.abutments || []).forEach((ab, idx) => {
      addDest(`poi-bridge-${br.id}-${idx}`, 'bridge', `Bridge Overlook`, ab.gx, ab.gy, { bridgeId: br.id });
    });
  }

  for (const prop of world.props || []) {
    if (prop.kind !== 'toro_lantern' && prop.kind !== 'wooden_bench' && prop.kind !== 'tsukubai_basin') {
      continue;
    }
    const px = Math.round(prop.gx);
    const py = Math.round(prop.gy);
    for (const [dx, dy] of MOTION_DIRS4) {
      const nb = cells.get(keyOf(px + dx, py + dy));
      if (nb && nb.walkable && nb.reachable && !seenDestKeys.has(nb.key)) {
        const label =
          prop.kind === 'wooden_bench'
            ? 'Pond Viewing Bench'
            : prop.kind === 'tsukubai_basin'
              ? 'Stone Basin'
              : 'Stone Lantern';
        addDest(`poi-${prop.id}`, prop.kind, label, nb.gx, nb.gy);
        break;
      }
    }
  }

  if (world.courtyard && Array.isArray(world.courtyard.tiles)) {
    for (const ct of world.courtyard.tiles) {
      addDest(`poi-court-${ct.gx}-${ct.gy}`, 'courtyard', 'Courtyard Deck', ct.gx, ct.gy);
    }
  }

  return {
    cells,
    walkableCells,
    destinations,
    hubKey,
    stats: {
      total: cells.size,
      walkable: walkableCount,
      reachable: walkableCells.length,
      bridges: bridgeCount,
      blockedWater,
      blockedBuilding,
      blockedObstacle,
      blockedLawn,
    },
  };
}

/**
 * Lightweight A* shortest-path search over `motionGrid`.
 * Returns ordered array of `{ gx, gy, surface, bridgeId, elev }` waypoints or `[]`.
 */
export function findMotionPath(motionGrid, start, goal) {
  if (!motionGrid || !motionGrid.cells || !start || !goal) return [];
  const startKey = keyOf(Math.round(start.gx), Math.round(start.gy));
  const goalKey = keyOf(Math.round(goal.gx), Math.round(goal.gy));
  const startCell = motionGrid.cells.get(startKey);
  const goalCell = motionGrid.cells.get(goalKey);
  if (!startCell || !goalCell || !startCell.walkable || !goalCell.walkable) return [];
  if (startKey === goalKey) {
    return [{ gx: startCell.gx, gy: startCell.gy, surface: startCell.surface, bridgeId: startCell.bridgeId, elev: startCell.elev }];
  }

  const open = new Map();
  const cameFrom = new Map();
  const dirTo = new Map();
  const gScore = new Map();

  gScore.set(startKey, 0);
  open.set(startKey, (Math.abs(goalCell.gx - startCell.gx) + Math.abs(goalCell.gy - startCell.gy)) * 0.65);

  while (open.size > 0) {
    let curKey = null;
    let bestF = Infinity;
    for (const [k, f] of open.entries()) {
      if (f < bestF) {
        bestF = f;
        curKey = k;
      }
    }
    if (!curKey) break;
    if (curKey === goalKey) break;
    open.delete(curKey);

    const cur = motionGrid.cells.get(curKey);
    const prevDir = dirTo.get(curKey) || null;
    const curG = gScore.get(curKey) ?? Infinity;

    for (const nb of getMotionNeighbors(motionGrid, cur.gx, cur.gy)) {
      const dx = nb.gx - cur.gx;
      const dy = nb.gy - cur.gy;
      const turnPenalty = prevDir && (prevDir[0] !== dx || prevDir[1] !== dy) ? 0.06 : 0;
      const tentativeG = curG + (nb.cost || 1) + turnPenalty;
      if (tentativeG < (gScore.get(nb.key) ?? Infinity)) {
        cameFrom.set(nb.key, curKey);
        dirTo.set(nb.key, [dx, dy]);
        gScore.set(nb.key, tentativeG);
        const h = (Math.abs(goalCell.gx - nb.gx) + Math.abs(goalCell.gy - nb.gy)) * 0.65;
        open.set(nb.key, tentativeG + h);
      }
    }
  }

  if (!cameFrom.has(goalKey)) return [];
  const chain = [];
  let k = goalKey;
  while (k) {
    const c = motionGrid.cells.get(k);
    if (c) {
      chain.push({ gx: c.gx, gy: c.gy, surface: c.surface, bridgeId: c.bridgeId, elev: c.elev });
    }
    if (k === startKey) break;
    k = cameFrom.get(k);
  }
  return chain.reverse();
}

/**
 * Checks whether a continuous world-grid coordinate (gx, gy) sits cleanly on a
 * walkable cell (or straight cardinal interpolation between two adjacent walkable cells).
 */
export function isMotionPositionWalkable(motionGrid, gx, gy) {
  if (!motionGrid || !motionGrid.cells) return false;
  const rx = Math.round(gx);
  const ry = Math.round(gy);
  const cell = motionGrid.cells.get(keyOf(rx, ry));
  return Boolean(cell && cell.walkable);
}

function pickSpriteForWorkspace(ws, index) {
  if (ws.spriteHint && BASE_BUILDING_IDS.includes(ws.spriteHint)) {
    return ws.spriteHint;
  }
  const cat = String(ws.category || ws.quarter || ws.name || '').toLowerCase();
  if (cat.includes('platform') || cat.includes('core') || cat.includes('daisugi')) return 'k01';
  if (cat.includes('knowledge') || cat.includes('pando') || cat.includes('vault')) return 'k02';
  if (cat.includes('app') || cat.includes('frontend') || cat.includes('tea')) return 'k03';
  if (cat.includes('doc') || cat.includes('lib') || cat.includes('spec') || cat.includes('archive')) return 'k04';
  if (cat.includes('craft') || cat.includes('atelier') || cat.includes('foundry') || cat.includes('lab')) return 'k05';
  if (cat.includes('sanctuary') || cat.includes('onsen') || cat.includes('family')) return 'k06';
  return BASE_BUILDING_IDS[index % BASE_BUILDING_IDS.length];
}

/**
 * Deterministic Kyoto Zen Garden architect.
 * Produces an artfully composed estate with:
 * - Organic 2-tile-wide meandering koi stream & lily pools
 * - Central Karesansui raked-sand courtyard & Willow Room Tea Pavilion
 * - Scenic workspace pavilions on both banks with generous breathing room
 * - A*-routed stepping-stone & mossy flagstone rock paths with automatic
 *   arched hinoki footbridges wherever paths cross water
 * - Stone toro lanterns, bamboo fences, mossy bank boulders, and layered
 *   perimeter maple/bamboo/willow/pine groves
 */
export function composeKyotoWorld(rawInput = DEFAULT_SAMPLE_INPUT, options = {}) {
  const seed = Math.max(1, Math.min(999999, Math.floor(Number(options.seed ?? 42) || 42)));
  const rng = mulberry32(seed);

  const workspaces = rawInput && Array.isArray(rawInput.workspaces)
    ? rawInput.workspaces
    : DEFAULT_SAMPLE_INPUT.workspaces;
  const rooms = rawInput && Array.isArray(rawInput.rooms)
    ? rawInput.rooms
    : DEFAULT_SAMPLE_INPUT.rooms;
  const conversations = rawInput && Array.isArray(rawInput.conversations)
    ? rawInput.conversations
    : DEFAULT_SAMPLE_INPUT.conversations;
  const approvals = rawInput && Array.isArray(rawInput.approvals)
    ? rawInput.approvals
    : DEFAULT_SAMPLE_INPUT.approvals;

  // Estate radius grows smoothly when workspaces plus extra Willow rooms expand
  const totalOuterBuildings = workspaces.length + Math.max(0, rooms.length - 1);
  const R = totalOuterBuildings > 14 ? 14 : totalOuterBuildings > 8 ? 12 : 10;
  const tiles = new Map();

  // 1. Initialize soft rounded rectangular garden estate
  for (let gx = -R; gx <= R; gx++) {
    for (let gy = -R; gy <= R; gy++) {
      // Gently clip far corner tips so the estate feels like a crafted garden island
      const cornerDist = Math.abs(gx) + Math.abs(gy);
      if (cornerDist > R * 2 - 2) continue;
      const noise = Math.sin(gx * 0.72 + seed * 0.31) * Math.cos(gy * 0.68 - seed * 0.23);
      const isTerraceEdge = gx === R || gy === R || cornerDist === R * 2 - 2;
      tiles.set(keyOf(gx, gy), {
        gx,
        gy,
        type: 'meadow',
        groundVariant: noise > 0.16 ? 'meadow_b' : 'meadow_a',
        elev: 0,
        isEdge: isTerraceEdge,
        isWaterBank: false,
        isPath: false,
        pathMask: 0,
        pathStyle: null,
        isBridgeDeck: false,
        occupiedBy: null,
        reservedClear: false,
      });
    }
  }

  // 2. Carve organic meandering 2-tile-wide turquoise koi stream
  const streamAlongX = seed % 2 === 0;
  const phase1 = rng() * Math.PI * 2;
  const phase2 = rng() * Math.PI * 2;
  const streamOffset = (rng() > 0.5 ? 1 : -1) * (1.8 + rng() * 0.9);
  const streamAmp = 1.6 + rng() * 0.8;
  const streamFreq = 0.26 + rng() * 0.08;
  const streamTiles = [];
  const streamCenterByAxis = new Map();

  for (let u = -R; u <= R; u++) {
    const rawV =
      streamOffset +
      Math.sin(u * streamFreq + phase1) * streamAmp +
      Math.cos(u * streamFreq * 0.55 + phase2) * 0.65;
    const vc = Math.round(rawV);
    streamCenterByAxis.set(u, vc);

    // Widen gently near u = -1..2 into a tranquil koi lily pool
    const nearPool = Math.abs(u - 1) <= 1;
    const widths = nearPool ? [-1, 0, 1] : [0, 1];
    for (const dv of widths) {
      const gx = streamAlongX ? u : vc + dv;
      const gy = streamAlongX ? vc + dv : u;
      const t = tiles.get(keyOf(gx, gy));
      if (!t) continue;
      t.type = 'water';
      t.elev = 0;
      t.waterVariant = nearPool && dv === 0 ? 'pond_koi_lily' : 'water';
      streamTiles.push(t);
    }
  }

  // Flag waterbank tiles adjacent to stream
  const DIRS4 = [
    [1, 0],
    [-1, 0],
    [0, 1],
    [0, -1],
  ];
  for (const wt of streamTiles) {
    for (const [dx, dy] of DIRS4) {
      const nb = tiles.get(keyOf(wt.gx + dx, wt.gy + dy));
      if (nb && nb.type !== 'water') {
        nb.isWaterBank = true;
      }
    }
  }

  // 3. Place central Karesansui raked-sand courtyard on the dry side opposite the stream bend
  const courtyardSign = streamOffset >= 0 ? -1 : 1;
  const courtCx = streamAlongX ? 0 : courtyardSign * 2;
  const courtCy = streamAlongX ? courtyardSign * 2 : 0;
  const courtHalfW = 2;
  const courtHalfH = 2;
  const courtyardTiles = [];

  for (let gx = courtCx - courtHalfW; gx <= courtCx + courtHalfW; gx++) {
    for (let gy = courtCy - courtHalfH; gy <= courtCy + courtHalfH; gy++) {
      const t = tiles.get(keyOf(gx, gy));
      if (!t || t.type === 'water') continue;
      t.type = 'sand';
      t.elev = 0.04;
    const isCorner =
      (gx === courtCx - courtHalfW || gx === courtCx + courtHalfW) &&
      (gy === courtCy - courtHalfH || gy === courtCy + courtHalfH);
    const isRippleSpot =
      (gx === courtCx + 1 && gy === courtCy + 1) ||
      (gx === courtCx - 1 && gy === courtCy + 1);
    t.sandVariant = isRippleSpot ? 'sand_raked_ripple' : isCorner ? 'sand_raked_nw_se' : 'sand_raked_nw_se';
      courtyardTiles.push(t);
    }
  }

  // Place the primary Willow Room Tea Pavilion on the serene back-center of the courtyard
  const willowRoom = rooms[0] || null;
  let willowGx = courtCx;
  let willowGy = courtCy - 1;
  // Ensure willow pavilion tile & immediate 1-ring don't sit in water
  const candidateWillow = [
    [courtCx, courtCy - 1],
    [courtCx - 1, courtCy],
    [courtCx, courtCy],
    [courtCx + 1, courtCy],
  ];
  for (const [wx, wy] of candidateWillow) {
    const t = tiles.get(keyOf(wx, wy));
    if (t && t.type !== 'water') {
      willowGx = wx;
      willowGy = wy;
      break;
    }
  }

  const pavilions = [];
  const occupiedFootprints = new Set();

  function markFootprint(cx, cy, id, radius = 1) {
    for (let dx = -radius; dx <= radius; dx++) {
      for (let dy = -radius; dy <= radius; dy++) {
        const k = keyOf(cx + dx, cy + dy);
        occupiedFootprints.add(k);
        const t = tiles.get(k);
        if (t && Math.abs(dx) <= 1 && Math.abs(dy) <= 1) {
          t.occupiedBy = id;
        }
      }
    }
  }

  // Hub door right in front of Willow Room in the raked courtyard
  const hubTile =
    tiles.get(keyOf(willowGx, willowGy + 1))?.type !== 'water'
      ? { gx: willowGx, gy: willowGy + 1 }
      : { gx: courtCx, gy: courtCy };

  let willowPavilion = null;
  if (willowRoom) {
    willowPavilion = {
      id: willowRoom.id || willowRoom.name || 'willow-room',
      kind: 'room',
      name: willowRoom.name || 'Willow Room',
      subtitle: willowRoom.subtitle || 'Willow Room',
      summary: willowRoom.notes || willowRoom.role || 'Shared room pavilion.',
      status: willowRoom.status || 'calm',
      gx: willowGx,
      gy: willowGy,
      elev: 0.08,
      doorTile: hubTile,
      spriteId: 'k03',
      preferredPackIds: [
        'k10_willow_room_pavilion',
        'willow_room_pavilion',
        'pavilion_willow',
        'teahouse_willow',
        'tea_pavilion',
      ],
      scale: 1.06,
      isHero: true,
      data: willowRoom,
      conversations: conversations.filter((c) => c.roomId === (willowRoom.id || willowRoom.name || 'willow-room')),
      approvals: [],
    };
    pavilions.push(willowPavilion);
    markFootprint(willowGx, willowGy, willowPavilion.id, 1);
  }

  // 4. Place workspace pavilions across scenic clearings on BOTH banks of the koi stream
  // Curated scenic candidate slots arranged harmoniously around the estate
  const ringSlots = [
    // Far bank (across the stream from the courtyard) so arched bridges always shine
    { gx: -5, gy: 5 },
    { gx: 5, gy: 5 },
    { gx: 6, gy: -1 },
    { gx: -1, gy: 6 },
    // Same bank serene terraces
    { gx: -6, gy: -4 },
    { gx: 5, gy: -6 },
    { gx: -6, gy: 1 },
    { gx: 1, gy: -6 },
    // Extended slots if more workspaces exist
    { gx: -8, gy: -1 },
    { gx: 8, gy: 2 },
    { gx: -3, gy: 8 },
    { gx: 3, gy: -8 },
  ];

  // Rotate and slightly perturb slots by seed while maintaining calm balance
  const slotShift = Math.floor(rng() * 4);
  const rotatedSlots = ringSlots.map((_, idx) => ringSlots[(idx + slotShift) % ringSlots.length]);

  function isSlotValidForBuilding(gx, gy, minDist = 4.4) {
    const center = tiles.get(keyOf(gx, gy));
    if (!center || center.type === 'water' || center.type === 'sand' || center.isEdge) return false;
    // Need clean 3x3 dry area (allow 1 corner to touch waterbank, never water itself)
    for (let dx = -1; dx <= 1; dx++) {
      for (let dy = -1; dy <= 1; dy++) {
        const t = tiles.get(keyOf(gx + dx, gy + dy));
        if (!t || t.type === 'water' || t.isEdge) return false;
        if (occupiedFootprints.has(keyOf(gx + dx, gy + dy))) return false;
      }
    }
    // Keep generous breathing room between every pavilion
    for (const p of pavilions) {
      const dist = Math.hypot(p.gx - gx, p.gy - gy);
      if (dist < minDist) return false;
    }
    return true;
  }

  function pickDoorTile(gx, gy) {
    // Prefer the cardinal neighbor of the 3x3 ring facing toward the courtyard hub
    const candidates = [
      { gx: gx, gy: gy + 2 },
      { gx: gx + 2, gy: gy },
      { gx: gx - 2, gy: gy },
      { gx: gx, gy: gy - 2 },
    ]
      .filter((c) => {
        const t = tiles.get(keyOf(c.gx, c.gy));
        return t && t.type !== 'water' && !occupiedFootprints.has(keyOf(c.gx, c.gy));
      })
      .sort(
        (a, b) =>
          Math.hypot(a.gx - hubTile.gx, a.gy - hubTile.gy) -
          Math.hypot(b.gx - hubTile.gx, b.gy - hubTile.gy)
      );
    if (candidates.length) return candidates[0];
    return { gx, gy: Math.min(R - 1, gy + 1) };
  }

  // Ensure a healthy mix of pavilions across both banks of the stream
  function bankSideOf(gx, gy) {
    const u = streamAlongX ? gx : gy;
    const v = streamAlongX ? gy : gx;
    const vc = streamCenterByAxis.get(u) ?? 0;
    return v >= vc ? 1 : -1;
  }
  const hubBank = bankSideOf(willowGx, willowGy);

  workspaces.forEach((ws, idx) => {
    const wantOppositeBank = idx % 2 === 0;
    let chosen = null;

    // Pass 1: curated slots matching desired bank
    for (const baseSlot of rotatedSlots) {
      const jx = baseSlot.gx + Math.round((rng() - 0.5) * 1.2);
      const jy = baseSlot.gy + Math.round((rng() - 0.5) * 1.2);
      const sideMatch = wantOppositeBank
        ? bankSideOf(jx, jy) !== hubBank
        : bankSideOf(jx, jy) === hubBank;
      if (sideMatch && isSlotValidForBuilding(jx, jy)) {
        chosen = { gx: jx, gy: jy };
        break;
      }
    }

    // Pass 2: any valid curated slot or dry clearing
    if (!chosen) {
      for (const baseSlot of rotatedSlots) {
        if (isSlotValidForBuilding(baseSlot.gx, baseSlot.gy)) {
          chosen = { gx: baseSlot.gx, gy: baseSlot.gy };
          break;
        }
      }
    }
    if (!chosen) {
      outer: for (let r = 4; r <= R - 2; r++) {
        for (let gx = -r; gx <= r; gx++) {
          for (let gy = -r; gy <= r; gy++) {
            if (isSlotValidForBuilding(gx, gy)) {
              chosen = { gx, gy };
              break outer;
            }
          }
        }
      }
    }

    if (!chosen) return;

    const doorTile = pickDoorTile(chosen.gx, chosen.gy);
    // Clear a calm gravel apron right beneath the pavilion
    const centerTile = tiles.get(keyOf(chosen.gx, chosen.gy));
    if (centerTile) centerTile.groundVariant = 'meadow_a';

    const spriteId = pickSpriteForWorkspace(ws, idx);
    const wsConvs = conversations.filter((c) => c.workspaceId === ws.id);
    const wsApprs = approvals.filter((a) => a.workspaceId === ws.id);

    const packBuildingByCategory = {
      apps: ['k07_bamboo_teahouse'],
      docs: ['k09_scriptorium_engawa'],
      sanctuary: ['k08_stone_bell_tower'],
    };
    const catKey = String(ws.category || '').toLowerCase();
    const preferredPackIds = [
      ...(packBuildingByCategory[catKey] || []),
      `building_${catKey}`,
      `pavilion_${spriteId}`,
    ];

    const pavilion = {
      id: ws.id || `ws-${idx}`,
      kind: 'workspace',
      name: ws.name || `Pavilion ${idx + 1}`,
      subtitle: ws.branch ? `branch ${ws.branch}` : ws.category || 'Workspace',
      summary: ws.summary || 'Active Kyoto garden workspace pavilion.',
      status: ws.status || 'calm',
      gx: chosen.gx,
      gy: chosen.gy,
      elev: 0.04,
      doorTile,
      spriteId,
      preferredPackIds,
      scale: 0.96,
      isHero: false,
      data: ws,
      conversations: wsConvs,
      approvals: wsApprs,
    };

    pavilions.push(pavilion);
    markFootprint(chosen.gx, chosen.gy, pavilion.id, 1);
  });

  // Place every additional Willow Room (rooms[1..N]) as a scenic lakeside or courtyard tea pavilion
  function findRoomSlot(rIdx) {
    const wantOppositeBank = rIdx % 2 === 0;
    // Pass 1: curated slots matching alternating banks
    for (const baseSlot of rotatedSlots) {
      const sideMatch = wantOppositeBank
        ? bankSideOf(baseSlot.gx, baseSlot.gy) !== hubBank
        : bankSideOf(baseSlot.gx, baseSlot.gy) === hubBank;
      if (sideMatch && isSlotValidForBuilding(baseSlot.gx, baseSlot.gy, 4.4)) {
        return { gx: baseSlot.gx, gy: baseSlot.gy };
      }
    }
    // Pass 2: any valid curated slot
    for (const baseSlot of rotatedSlots) {
      if (isSlotValidForBuilding(baseSlot.gx, baseSlot.gy, 4.4)) {
        return { gx: baseSlot.gx, gy: baseSlot.gy };
      }
    }
    // Pass 3: dry estate clearings preferring scenic waterbank proximity, relaxing spacing only if crowded
    for (const minDist of [4.4, 3.2, 2.2]) {
      let fallbackSlot = null;
      for (let r = 3; r <= R - 2; r++) {
        for (let gx = -r; gx <= r; gx++) {
          for (let gy = -r; gy <= r; gy++) {
            if (!isSlotValidForBuilding(gx, gy, minDist)) continue;
            const t = tiles.get(keyOf(gx, gy));
            if (t && t.isWaterBank) return { gx, gy };
            if (!fallbackSlot) fallbackSlot = { gx, gy };
          }
        }
      }
      if (fallbackSlot) return fallbackSlot;
    }
    // Pass 4: guaranteed non-water fallback so zero Willow rooms are ever dropped
    for (let r = 2; r <= R - 1; r++) {
      for (let gx = -r; gx <= r; gx++) {
        for (let gy = -r; gy <= r; gy++) {
          const t = tiles.get(keyOf(gx, gy));
          if (!t || t.type === 'water' || t.isEdge) continue;
          if (!occupiedFootprints.has(keyOf(gx, gy))) return { gx, gy };
        }
      }
    }
    return { gx: Math.min(R - 1, courtCx + 2 + rIdx), gy: courtCy };
  }

  rooms.slice(1).forEach((rm, rIdx) => {
    const chosen = findRoomSlot(rIdx);
    const doorTile = pickDoorTile(chosen.gx, chosen.gy);
    const centerTile = tiles.get(keyOf(chosen.gx, chosen.gy));
    if (centerTile) centerTile.groundVariant = 'meadow_a';
    const roomPav = {
      id: rm.id || rm.name || `room-${rIdx + 1}`,
      kind: 'room',
      name: rm.name || `Room ${rIdx + 2}`,
      subtitle: rm.subtitle || 'Willow Room',
      summary: rm.notes || rm.role || 'Shared room pavilion.',
      status: rm.status || 'calm',
      gx: chosen.gx,
      gy: chosen.gy,
      elev: 0.06,
      doorTile,
      spriteId: 'k03',
      preferredPackIds: [
        'k10_willow_room_pavilion',
        'willow_room_pavilion',
        'pavilion_willow',
        'teahouse_willow',
        'tea_pavilion',
        'k07_bamboo_teahouse',
      ],
      scale: 0.98,
      isHero: false,
      data: rm,
      conversations: conversations.filter((c) => c.roomId === (rm.id || rm.name)),
      approvals: [],
    };
    pavilions.push(roomPav);
    markFootprint(chosen.gx, chosen.gy, roomPav.id, 1);
  });

  // 5. Route artful stepping-stone & flagstone rock paths from hub to every pavilion door
  const pathTileSet = new Set();

  function routePath(start, goal) {
    const startKey = keyOf(start.gx, start.gy);
    const goalKey = keyOf(goal.gx, goal.gy);
    const open = new Map();
    const cameFrom = new Map();
    const gScore = new Map();
    const dirTo = new Map();

    gScore.set(startKey, 0);
    open.set(startKey, Math.abs(goal.gx - start.gx) + Math.abs(goal.gy - start.gy));

    while (open.size > 0) {
      let curKey = null;
      let bestF = Infinity;
      for (const [k, f] of open.entries()) {
        if (f < bestF) {
          bestF = f;
          curKey = k;
        }
      }
      if (!curKey) break;
      if (curKey === goalKey) break;
      open.delete(curKey);

      const [cx, cy] = curKey.split(',').map(Number);
      const curTile = tiles.get(curKey);
      const prevDir = dirTo.get(curKey) || null;

      for (const [dx, dy] of DIRS4) {
        const nx = cx + dx;
        const ny = cy + dy;
        const nKey = keyOf(nx, ny);
        const nTile = tiles.get(nKey);
        if (!nTile) continue;

        // Never route through building footprints unless it is the exact goal/start
        if (nKey !== goalKey && nKey !== startKey && occupiedFootprints.has(nKey)) {
          continue;
        }

        // Prevent walking lengthwise along the stream: water crossings must go straight across
        if (nTile.type === 'water') {
          const movingPerpToStream = streamAlongX ? dx === 0 : dy === 0;
          if (!movingPerpToStream) continue;
        }
        // Prevent turning mid-water
        if (curTile && curTile.type === 'water' && prevDir) {
          if (prevDir[0] !== dx || prevDir[1] !== dy) continue;
        }

        let stepCost = 1.0;
        if (pathTileSet.has(nKey)) stepCost = 0.42; // encourage calm main walkways branching cleanly
        else if (nTile.type === 'sand') stepCost = 0.65;
        else if (nTile.type === 'water') stepCost = 2.8;
        else if (nTile.isEdge) stepCost = 2.5;

        if (prevDir && (prevDir[0] !== dx || prevDir[1] !== dy)) {
          stepCost += 0.32;
        }

        const tentativeG = (gScore.get(curKey) ?? Infinity) + stepCost;
        if (tentativeG < (gScore.get(nKey) ?? Infinity)) {
          cameFrom.set(nKey, curKey);
          dirTo.set(nKey, [dx, dy]);
          gScore.set(nKey, tentativeG);
          const h = Math.abs(goal.gx - nx) + Math.abs(goal.gy - ny);
          open.set(nKey, tentativeG + h);
        }
      }
    }

    // Reconstruct path
    const chain = [];
    let k = goalKey;
    if (!cameFrom.has(k) && k !== startKey) return chain;
    while (k) {
      const [x, y] = k.split(',').map(Number);
      chain.push({ gx: x, gy: y });
      if (k === startKey) break;
      k = cameFrom.get(k);
    }
    return chain.reverse();
  }

  const routedPaths = [];
  for (const pav of pavilions) {
    if (willowPavilion && pav === willowPavilion) continue;
    const chain = routePath(hubTile, pav.doorTile);
    if (chain.length) {
      routedPaths.push({ targetId: pav.id, chain });
      for (const pt of chain) {
        const k = keyOf(pt.gx, pt.gy);
        pathTileSet.add(k);
        const t = tiles.get(k);
        if (t) {
          t.isPath = true;
          t.pathStyle = t.type === 'sand' ? 'courtyard_step' : 'stepping_stone';
        }
      }
    }
  }

  // Also step-connect each pavilion door 1 tile inward toward the building entry
  for (const pav of pavilions) {
    const t = tiles.get(keyOf(pav.doorTile.gx, pav.doorTile.gy));
    if (t && t.type !== 'water') {
      t.isPath = true;
      pathTileSet.add(keyOf(t.gx, t.gy));
    }
  }

  // Compute 4-neighbor connectivity bitmask for every path tile
  // Bitmask: 1=N(gy-1), 2=E(gx+1), 4=S(gy+1), 8=W(gx-1)
  for (const k of pathTileSet) {
    const t = tiles.get(k);
    if (!t) continue;
    let mask = 0;
    if (pathTileSet.has(keyOf(t.gx, t.gy - 1))) mask |= 1;
    if (pathTileSet.has(keyOf(t.gx + 1, t.gy))) mask |= 2;
    if (pathTileSet.has(keyOf(t.gx, t.gy + 1))) mask |= 4;
    if (pathTileSet.has(keyOf(t.gx - 1, t.gy))) mask |= 8;
    t.pathMask = mask;
  }

  // 6. Group water-crossing path tiles into arched hinoki footbridges!
  const bridges = [];
  const visitedWaterPath = new Set();

  for (const k of pathTileSet) {
    const t = tiles.get(k);
    if (!t || t.type !== 'water' || visitedWaterPath.has(k)) continue;

    // Collect contiguous water-path tiles along the crossing axis
    const axis = streamAlongX ? 'y' : 'x';
    const span = [t];
    visitedWaterPath.add(k);

    for (const stepDir of [-1, 1]) {
      let cur = t;
      while (true) {
        const nx = axis === 'x' ? cur.gx + stepDir : cur.gx;
        const ny = axis === 'y' ? cur.gy + stepDir : cur.gy;
        const nk = keyOf(nx, ny);
        const nt = tiles.get(nk);
        if (nt && nt.type === 'water' && nt.isPath && !visitedWaterPath.has(nk)) {
          span.push(nt);
          visitedWaterPath.add(nk);
          cur = nt;
        } else {
          break;
        }
      }
    }

    span.sort((a, b) => (axis === 'x' ? a.gx - b.gx : a.gy - b.gy));
    for (const st of span) st.isBridgeDeck = true;

    const first = span[0];
    const last = span[span.length - 1];
    const centerGx = (first.gx + last.gx) * 0.5;
    const centerGy = (first.gy + last.gy) * 0.5;

    bridges.push({
      id: `bridge-${bridges.length + 1}`,
      axis, // 'x' spans along gx (NW-SE), 'y' spans along gy (NE-SW)
      spanTiles: span.map((s) => ({ gx: s.gx, gy: s.gy })),
      length: span.length,
      centerGx,
      centerGy,
      style: 'arch',
      abutments: [
        { gx: axis === 'x' ? first.gx - 1 : first.gx, gy: axis === 'y' ? first.gy - 1 : first.gy },
        { gx: axis === 'x' ? last.gx + 1 : last.gx, gy: axis === 'y' ? last.gy + 1 : last.gy },
      ],
    });
  }

  // Assign distinct crossing styles: arched hinoki footbridges primarily, plus basalt stepping stones if >= 2 crossings
  bridges.forEach((br, idx) => {
    br.style = bridges.length >= 2 && idx === bridges.length - 1 ? 'stepping_stones' : 'arch';
  });

  // 7. Composed Garden Accents: Toro Stone Lanterns, Bamboo Fences, Zen Boulders, Moss Tufts
  const props = [];
  const groundDecals = [];
  const usedPropTiles = new Set();

  function canPlaceProp(gx, gy, allowSand = false) {
    const k = keyOf(gx, gy);
    const t = tiles.get(k);
    if (!t) return false;
    if (t.type === 'water') return false;
    if (!allowSand && t.type === 'sand') return false;
    if (t.isPath) return false;
    if (occupiedFootprints.has(k)) return false;
    if (usedPropTiles.has(k)) return false;
    return true;
  }

  function addProp(prop) {
    usedPropTiles.add(keyOf(Math.round(prop.gx), Math.round(prop.gy)));
    props.push(prop);
  }

  // 7a. Zen boulder cluster inside one tranquil corner of the Karesansui courtyard
  const zenCorners = [
    { gx: courtCx - courtHalfW, gy: courtCy + courtHalfH },
    { gx: courtCx + courtHalfW, gy: courtCy + courtHalfH },
    { gx: courtCx + courtHalfW, gy: courtCy - courtHalfH },
  ];
  for (const c of zenCorners) {
    if (canPlaceProp(c.gx, c.gy, true)) {
      addProp({
        id: `zen-boulder-${c.gx}-${c.gy}`,
        kind: 'zen_boulder',
        gx: c.gx,
        gy: c.gy,
        elev: 0.05,
        scale: 0.92,
        flipX: rng() > 0.5,
      });
      break;
    }
  }

  // 7b. Carved stone Toro lanterns at bridge abutments & pavilion doors
  for (const br of bridges) {
    const ab = br.abutments[0];
    const sideCandidates =
      br.axis === 'x'
        ? [
            { gx: ab.gx, gy: ab.gy - 1 },
            { gx: ab.gx, gy: ab.gy + 1 },
          ]
        : [
            { gx: ab.gx - 1, gy: ab.gy },
            { gx: ab.gx + 1, gy: ab.gy },
          ];
    for (const sc of sideCandidates) {
      if (canPlaceProp(sc.gx, sc.gy, true)) {
        addProp({
          id: `lantern-bridge-${br.id}`,
          kind: 'toro_lantern',
          gx: sc.gx,
          gy: sc.gy,
          elev: 0.04,
          scale: 0.96,
          flipX: false,
          emitsLight: true,
        });
        break;
      }
    }
  }

  for (const pav of pavilions) {
    const d = pav.doorTile;
    const lanternSpots = [
      { gx: d.gx - 1, gy: d.gy },
      { gx: d.gx + 1, gy: d.gy },
      { gx: d.gx, gy: d.gy - 1 },
      { gx: d.gx, gy: d.gy + 1 },
    ];
    const hasAppr = Array.isArray(pav.approvals) && pav.approvals.length > 0;
    for (const ls of lanternSpots) {
      if (canPlaceProp(ls.gx, ls.gy, pav.isHero)) {
        addProp({
          id: `lantern-${pav.id}`,
          kind: 'toro_lantern',
          gx: ls.gx,
          gy: ls.gy,
          elev: pav.isHero ? 0.06 : 0.02,
          scale: pav.isHero ? 1.04 : 0.9,
          flipX: rng() > 0.5,
          emitsLight: true,
          isApprovalLantern: hasAppr,
          pavilionId: pav.id,
          workspaceName: pav.name,
          approvals: hasAppr ? pav.approvals : [],
        });
        break;
      }
    }
  }

  // 7c. Low Bamboo Fences (takegaki) neatly framing courtyard flanks
  const fenceLines = [
    { gx: courtCx - courtHalfW - 1, gy: courtCy - 1, axis: 'y' },
    { gx: courtCx - courtHalfW - 1, gy: courtCy, axis: 'y' },
    { gx: courtCx + courtHalfW + 1, gy: courtCy - 1, axis: 'y' },
    { gx: courtCx - 1, gy: courtCy - courtHalfH - 1, axis: 'x' },
    { gx: courtCx + 1, gy: courtCy - courtHalfH - 1, axis: 'x' },
  ];
  for (const fl of fenceLines) {
    if (canPlaceProp(fl.gx, fl.gy, false)) {
      addProp({
        id: `fence-${fl.gx}-${fl.gy}`,
        kind: 'bamboo_fence',
        axis: fl.axis,
        gx: fl.gx,
        gy: fl.gy,
        elev: 0.02,
        scale: 0.95,
        flipX: false,
      });
    }
  }

  // 7c2. Signature Kyoto courtyard & lakeside accents (tsukubai basin, cedar bench, torii gate, trail post)
  const tsukubaiSpots = [
    { gx: willowGx - 2, gy: willowGy + 1 },
    { gx: willowGx + 2, gy: willowGy + 1 },
    { gx: courtCx - courtHalfW, gy: courtCy },
  ];
  for (const sp of tsukubaiSpots) {
    if (canPlaceProp(sp.gx, sp.gy, true)) {
      addProp({
        id: `tsukubai-${sp.gx}-${sp.gy}`,
        kind: 'tsukubai_basin',
        gx: sp.gx,
        gy: sp.gy,
        elev: 0.04,
        scale: 1.0,
        flipX: false,
      });
      break;
    }
  }

  // Cedar bench overlooking the koi pond bank
  for (const t of tiles.values()) {
    if (!t.isWaterBank || t.isPath || t.type === 'sand') continue;
    if (Math.hypot(t.gx - courtCx, t.gy - courtCy) <= 4.5 && canPlaceProp(t.gx, t.gy, false)) {
      addProp({
        id: `bench-${t.gx}-${t.gy}`,
        kind: 'wooden_bench',
        gx: t.gx,
        gy: t.gy,
        elev: 0.02,
        scale: 1.0,
        flipX: false,
      });
      break;
    }
  }

  // Weathered cedar torii garden gate on an open scenic path edge well clear of pavilions
  const outerPathNodes = Array.from(pathTileSet)
    .map((k) => tiles.get(k))
    .filter((t) => {
      if (!t || t.type !== 'meadow') return false;
      if (Math.hypot(t.gx - courtCx, t.gy - courtCy) < 4.0) return false;
      return pavilions.every((p) => Math.hypot(p.gx - t.gx, p.gy - t.gy) >= 2.8);
    });
  if (outerPathNodes.length) {
    const gateAnchor = outerPathNodes[Math.floor(rng() * outerPathNodes.length)];
    for (const [dx, dy] of DIRS4) {
      const gx = gateAnchor.gx + dx;
      const gy = gateAnchor.gy + dy;
      const farEnough = pavilions.every((p) => Math.hypot(p.gx - gx, p.gy - gy) >= 2.7);
      if (farEnough && canPlaceProp(gx, gy, false)) {
        addProp({
          id: `torii-${gx}-${gy}`,
          kind: 'torii_gate',
          gx,
          gy,
          elev: 0.02,
          scale: 0.96,
          flipX: false,
        });
        break;
      }
    }
  }

  // Granite bridge trail post on second abutment of the primary bridge
  if (bridges.length > 0) {
    const br0 = bridges[0];
    const ab2 = br0.abutments[1];
    const postSpots =
      br0.axis === 'x'
        ? [
            { gx: ab2.gx, gy: ab2.gy - 1 },
            { gx: ab2.gx, gy: ab2.gy + 1 },
          ]
        : [
            { gx: ab2.gx - 1, gy: ab2.gy },
            { gx: ab2.gx + 1, gy: ab2.gy },
          ];
    for (const ps of postSpots) {
      if (canPlaceProp(ps.gx, ps.gy, true)) {
        addProp({
          id: `bridge-post-${br0.id}`,
          kind: 'bridge_post',
          gx: ps.gx,
          gy: ps.gy,
          elev: 0.02,
          scale: 0.96,
          flipX: false,
        });
        break;
      }
    }
  }

  // Sculpted karikomi azalea & moss boulder clusters at scenic meadow corners
  let azaleaCount = 0;
  for (const t of tiles.values()) {
    if (azaleaCount >= 5) break;
    if (t.type !== 'meadow' || t.isPath) continue;
    const distCenter = Math.hypot(t.gx - courtCx, t.gy - courtCy);
    if (distCenter >= 3.2 && distCenter <= 7.5 && canPlaceProp(t.gx, t.gy, false) && rng() < 0.08) {
      addProp({
        id: `azalea-${t.gx}-${t.gy}`,
        kind: 'azalea_cluster',
        gx: t.gx,
        gy: t.gy,
        elev: 0.0,
        scale: 0.88 + rng() * 0.22,
        flipX: rng() > 0.5,
      });
      azaleaCount++;
    }
  }

  // 7d. Mossy river boulders & delicate moss cushions along water banks
  let bankRockCount = 0;
  for (const t of tiles.values()) {
    if (!t.isWaterBank || t.isPath || t.type === 'sand') continue;
    if (!canPlaceProp(t.gx, t.gy, false)) continue;
    const roll = rng();
    if (roll < 0.22 && bankRockCount < 10) {
      addProp({
        id: `bank-rock-${t.gx}-${t.gy}`,
        kind: roll < 0.12 ? 'river_boulder' : 'zen_boulder',
        gx: t.gx,
        gy: t.gy,
        elev: 0.0,
        scale: 0.72 + rng() * 0.26,
        flipX: rng() > 0.5,
      });
      bankRockCount++;
    } else if (roll < 0.36) {
      groundDecals.push({
        id: `moss-${t.gx}-${t.gy}`,
        kind: 'moss_cushion_patch',
        romanKind: roll < 0.29 ? 'wildflowers_lavender' : 'wildflowers_warm',
        gx: t.gx + (rng() - 0.5) * 0.22,
        gy: t.gy + (rng() - 0.5) * 0.22,
        scale: 0.62 + rng() * 0.24,
        flipX: rng() > 0.5,
      });
    }
  }

  // 8. Layered Perimeter Groves & Breathing Room
  // Keep center sunlit lawns open (>45% unobstructed); cluster trees gracefully
  // along outer back margins (gx + gy <= 3 or outer ring) and waterbanks!
  const trees = [];
  const treeCoords = [];

  function canPlaceTree(gx, gy) {
    if (!canPlaceProp(gx, gy, false)) return false;
    // Never place tall trees directly in front of any pavilion door (preserve sightlines!)
    for (const p of pavilions) {
      const dx = gx - p.gx;
      const dy = gy - p.gy;
      const dist = Math.hypot(dx, dy);
      if (dist < 2.2) return false;
      // Front-south screen cone in isometric view is (+dx, +dy)
      if (dx >= 0 && dy >= 0 && dx + dy <= 3.5) return false;
    }
    // Keep soft spacing between individual trees so canopies look layered, not mashed
    for (const tc of treeCoords) {
      if (Math.hypot(tc.gx - gx, tc.gy - gy) < 1.65) return false;
    }
    return true;
  }

  // 8a. Weeping Willows gracing the koi stream bend & Willow Room backdrop
  let willowCount = 0;
  for (const t of tiles.values()) {
    if (!t.isWaterBank) continue;
    if (willowCount >= 3) break;
    if (canPlaceTree(t.gx, t.gy) && rng() < 0.38) {
      trees.push({
        id: `willow-${t.gx}-${t.gy}`,
        kind: 'tree_weeping_willow',
        gx: t.gx,
        gy: t.gy,
        elev: 0.0,
        scale: 0.94 + rng() * 0.16,
        flipX: rng() > 0.5,
      });
      usedPropTiles.add(keyOf(t.gx, t.gy));
      treeCoords.push({ gx: t.gx, gy: t.gy });
      willowCount++;
    }
  }

  // 8b. Outer perimeter Kyoto groves (Bamboo, Crimson Maple, Autumn Gold, Sakura, Stone Pine)
  const perimeterTreePalette = [
    'tree_red_maple',
    'tree_bamboo_grove',
    'tree_stone_pine',
    'tree_sakura',
    'tree_autumn_maple_gold',
    'grove_trees',
    'tree_courtyard_oak',
  ];

  // Collect perimeter candidates sorted from back (NW/N/NE) to sides
  const perimeterCandidates = [];
  for (const t of tiles.values()) {
    if (t.type !== 'meadow' || t.isPath) continue;
    const edgeDist = Math.min(R - Math.abs(t.gx), R - Math.abs(t.gy));
    const isBackRim = t.gx <= -R + 3 || t.gy <= -R + 3;
    const isOuterMargin = edgeDist <= 2;
    if (isBackRim || isOuterMargin) {
      perimeterCandidates.push({ t, isBackRim, edgeDist });
    }
  }

  // Deterministic shuffle with gentle priority for the scenic back hillside
  perimeterCandidates.sort((a, b) => {
    const scoreA = (a.isBackRim ? 0 : 1) + (hashString(`${seed}:${a.t.gx}:${a.t.gy}`) % 100) / 100;
    const scoreB = (b.isBackRim ? 0 : 1) + (hashString(`${seed}:${b.t.gx}:${b.t.gy}`) % 100) / 100;
    return scoreA - scoreB;
  });

  const maxPerimeterTrees = 26;
  for (const cand of perimeterCandidates) {
    if (trees.length >= maxPerimeterTrees) break;
    const { t, isBackRim } = cand;
    // Keep front-most bottom edge light and airy so it never hides pavilions
    if (t.gx >= R - 1 && t.gy >= R - 1) continue;
    if (!isBackRim && rng() > 0.42) continue;
    if (!canPlaceTree(t.gx, t.gy)) continue;

    // Pick species in natural clusters based on angular sector around the garden
    const sector = Math.atan2(t.gy, t.gx);
    let kind;
    if (sector < -1.8) kind = rng() < 0.62 ? 'tree_bamboo_grove' : 'tree_stone_pine';
    else if (sector < -0.5) kind = rng() < 0.45 ? 'tree_sakura' : 'tree_red_maple';
    else if (sector < 0.8) kind = rng() < 0.45 ? 'tree_sakura' : rng() < 0.72 ? 'tree_autumn_maple_gold' : 'tree_stone_pine';
    else kind = perimeterTreePalette[Math.floor(rng() * perimeterTreePalette.length)];

    trees.push({
      id: `tree-${t.gx}-${t.gy}`,
      kind,
      gx: t.gx,
      gy: t.gy,
      elev: 0.0,
      scale: (isBackRim ? 0.94 : 0.84) + rng() * 0.22,
      flipX: rng() > 0.5,
    });
    usedPropTiles.add(keyOf(t.gx, t.gy));
    treeCoords.push({ gx: t.gx, gy: t.gy });
  }

  // 8c. Sparse botanical accents tucked gently near path corners & outer meadow
  for (const t of tiles.values()) {
    if (t.type !== 'meadow' || t.isPath || occupiedFootprints.has(keyOf(t.gx, t.gy))) continue;
    if (usedPropTiles.has(keyOf(t.gx, t.gy))) continue;
    let nearPath = false;
    for (const [dx, dy] of DIRS4) {
      if (pathTileSet.has(keyOf(t.gx + dx, t.gy + dy))) {
        nearPath = true;
        break;
      }
    }
    const edgeDist = Math.min(R - Math.abs(t.gx), R - Math.abs(t.gy));
    const isOuterBand = edgeDist <= 3;
    const chance = nearPath ? 0.15 : isOuterBand ? 0.09 : 0;
    if (chance > 0 && rng() < chance) {
      const r = rng();
      groundDecals.push({
        id: `decal-${t.gx}-${t.gy}`,
        kind: r < 0.58 ? 'moss_cushion_patch' : r < 0.80 ? 'wildflowers_warm' : 'wildflowers_lavender',
        romanKind: r < 0.52 ? 'wildflowers_lavender' : 'wildflowers_warm',
        gx: t.gx + (rng() - 0.5) * 0.28,
        gy: t.gy + (rng() - 0.5) * 0.28,
        scale: 0.58 + rng() * 0.22,
        flipX: rng() > 0.5,
      });
    }
  }

  // 9. Build deterministic walkability & motion grid and place grounded garden visitors
  const worldDraft = {
    seed,
    radius: R,
    streamAlongX,
    tiles,
    hubTile,
    courtyard: { cx: courtCx, cy: courtCy, halfW: courtHalfW, halfH: courtHalfH, tiles: courtyardTiles },
    pavilions,
    bridges,
    props,
    trees,
  };
  const motionGrid = buildMotionGrid(worldDraft);

  function nearestWalkableCell(gx, gy, avoidKeys = null) {
    const exact = motionGrid.cells.get(keyOf(Math.round(gx), Math.round(gy)));
    if (exact && exact.walkable && exact.reachable && (!avoidKeys || !avoidKeys.has(exact.key))) {
      return exact;
    }
    let best = null;
    let bestDist = Infinity;
    for (const c of motionGrid.walkableCells) {
      if (avoidKeys && avoidKeys.has(c.key)) continue;
      const d = Math.hypot(c.gx - gx, c.gy - gy);
      if (d < bestDist) {
        bestDist = d;
        best = c;
      }
    }
    return best || exact || motionGrid.walkableCells[0] || null;
  }

  function pickInitialDestination(startCell, visitorIdx, preferCrossBridge) {
    const dests = motionGrid.destinations;
    if (!startCell || !dests.length) return null;
    const startBank = bankSideOf(startCell.gx, startCell.gy);
    const ranked = dests
      .filter((d) => Math.abs(d.gx - startCell.gx) + Math.abs(d.gy - startCell.gy) >= 3)
      .map((d) => {
        const oppBank = bankSideOf(d.gx, d.gy) !== startBank;
        const dist = Math.abs(d.gx - startCell.gx) + Math.abs(d.gy - startCell.gy);
        const h = hashString(`${seed}:${visitorIdx}:init:${d.key}`) % 100;
        let score = h;
        if (preferCrossBridge && oppBank) score -= 240;
        if (d.kind === 'pavilion' || d.kind === 'teahouse' || d.kind === 'bridge') score -= 45;
        if (dist >= 4 && dist <= 16) score -= 20;
        return { d, score };
      })
      .sort((a, b) => a.score - b.score);

    for (const item of ranked) {
      const route = findMotionPath(motionGrid, startCell, item.d);
      if (route.length >= 2) return { dest: item.d, path: route };
    }
    return null;
  }

  const visitors = [];
  const usedStartKeys = new Set();
  const paletteAccents = ['#c95832', '#268078', '#b9822c', '#5b6ea6', '#3d7c54'];
  conversations.forEach((conv, idx) => {
    const anchorPav =
      pavilions.find((p) => p.id === conv.workspaceId || p.id === conv.roomId) ||
      willowPavilion ||
      pavilions[0];
    if (!anchorPav) return;

    const startCell = nearestWalkableCell(anchorPav.doorTile.gx, anchorPav.doorTile.gy, usedStartKeys);
    if (!startCell) return;
    usedStartKeys.add(startCell.key);

    const isWorking = (conv.state || 'calm') === 'working';
    const preferCrossBridge = bridges.length > 0 && (idx === 0 || idx === 1 || isWorking);
    const initialPlan = pickInitialDestination(startCell, idx, preferCrossBridge);
    const initPath = initialPlan ? initialPlan.path : [];
    const ground = sampleGroundElevation(worldDraft, startCell.gx, startCell.gy);

    let facingRight = (hashString(`${conv.id || idx}:dir`) & 1) === 1;
    if (initPath.length >= 2) {
      const dgx = initPath[1].gx - initPath[0].gx;
      const dgy = initPath[1].gy - initPath[0].gy;
      const screenVx = (dgx - dgy) * HALF_W;
      if (Math.abs(screenVx) > 0.01) facingRight = screenVx > 0;
    }

    const startPaused = !isWorking && idx % 2 === 1 && initPath.length >= 2;

    visitors.push({
      id: conv.id || `visitor-${idx}`,
      name: conv.agent || conv.title || `Guest ${idx + 1}`,
      title: conv.title || 'Conversation',
      state: conv.state || 'calm',
      gx: startCell.gx,
      gy: startCell.gy,
      elev: ground.elev,
      color: paletteAccents[idx % paletteAccents.length],
      pavilionId: anchorPav.id,
      data: conv,
      motion: {
        homeGx: startCell.gx,
        homeGy: startCell.gy,
        path: initPath,
        waypointIdx: 0,
        segProgress: 0,
        speed: isWorking ? 1.25 : 0.88,
        state: initPath.length >= 2 ? (startPaused ? 'paused' : 'walking') : 'paused',
        pauseRemaining: startPaused ? 0.55 + (idx % 3) * 0.25 : 0,
        walkPhase: (idx * 1.3) % (Math.PI * 2),
        facingRight,
        onBridge: ground.onBridge,
        destLabel: initialPlan ? initialPlan.dest.label : anchorPav.name,
        destGx: initialPlan ? initialPlan.dest.gx : startCell.gx,
        destGy: initialPlan ? initialPlan.dest.gy : startCell.gy,
        stepCounter: 1,
      },
    });
  });

  // 10. Place gentle swimming koi paths inside the stream
  const koiFish = [];
  const koiColors = ['#e86238', '#f5f2ea', '#e8a238', '#d94832'];
  for (let i = 0; i < Math.min(7, Math.max(4, Math.floor(streamTiles.length / 6))); i++) {
    const pick = streamTiles[Math.floor(rng() * streamTiles.length)];
    if (!pick) continue;
    koiFish.push({
      gx: pick.gx + (rng() - 0.5) * 0.4,
      gy: pick.gy + (rng() - 0.5) * 0.4,
      phase: rng() * Math.PI * 2,
      speed: 0.25 + rng() * 0.22,
      radius: 0.22 + rng() * 0.2,
      color: koiColors[i % koiColors.length],
      size: 3.2 + rng() * 1.8,
    });
  }

  // Sort ground tiles back-to-front
  const sortedTiles = Array.from(tiles.values()).sort((a, b) => {
    const da = a.gx + a.gy;
    const db = b.gx + b.gy;
    if (da !== db) return da - db;
    return a.gx - b.gx;
  });

  const meadowOpenCount = sortedTiles.filter(
    (t) => t.type === 'meadow' && !t.isPath && !occupiedFootprints.has(keyOf(t.gx, t.gy)) && !usedPropTiles.has(keyOf(t.gx, t.gy))
  ).length;

  return {
    seed,
    radius: R,
    streamAlongX,
    hubTile,
    tiles,
    sortedTiles,
    streamTiles,
    courtyard: { cx: courtCx, cy: courtCy, halfW: courtHalfW, halfH: courtHalfH, tiles: courtyardTiles },
    pavilions,
    routedPaths,
    pathTileCount: pathTileSet.size,
    bridges,
    props,
    trees,
    groundDecals,
    visitors,
    koiFish,
    motionGrid,
    stats: {
      totalTiles: sortedTiles.length,
      waterTiles: streamTiles.length,
      sandTiles: courtyardTiles.length,
      pathTiles: pathTileSet.size,
      walkableTiles: motionGrid.stats.reachable,
      bridges: bridges.length,
      pavilions: pavilions.length,
      lanterns: props.filter((p) => p.kind === 'toro_lantern').length,
      fences: props.filter((p) => p.kind === 'bamboo_fence').length,
      trees: trees.length,
      visitors: visitors.length,
      approvals: approvals.length,
      openMeadowRatio: Number((meadowOpenCount / Math.max(1, sortedTiles.length)).toFixed(2)),
    },
  };
}

/**
 * Reusable 2.5D Kyoto Zen Garden Canvas renderer.
 * Supports Day / Golden Hour / Lantern Night, depth-sorted painter's algorithm,
 * Pack A & Pack B auto-upgrade, subtle drifting petals, water shimmer, lantern
 * glow halos, touch pan/pinch, keyboard pan/zoom, and click/hover hit testing.
 */
export class KyotoGardenRenderer {
  constructor(canvas, options = {}) {
    this.canvas = canvas;
    this.ctx = canvas.getContext('2d');
    this.assets = options.assets || null;
    this.world = options.world || null;
    this.atmosphereId = options.atmosphere || 'day';
    this.skinId = SKINS[options.skin] ? options.skin : 'kyoto';
    this.showPaths = options.showPaths ?? true;
    this.showLabels = options.showLabels ?? true;
    this.showGrid = options.showGrid ?? false;
    this.showMotionGrid = options.showMotionGrid ?? false;

    this.camera = { x: 0, y: 24, zoom: 1.0, targetZoom: 1.0 };
    this.selectedId = null;
    this.hoveredId = null;
    this.hitTargets = [];
    this.labelHitTargets = [];
    this._meadowCache = { key: null, canvas: null, ox: 0, oy: 0, w: 0, h: 0 };
    this._featheredCache = new Map();

    this.dpr = Math.min((typeof window !== 'undefined' && window.devicePixelRatio) || 1, 2);
    this.vw = 1280;
    this.vh = 800;

    this.reducedMotion =
      typeof window !== 'undefined' &&
      window.matchMedia &&
      window.matchMedia('(prefers-reduced-motion: reduce)').matches;

    this.paused = false;
    this.rafId = null;
    this.lastTime = 0;
    this.elapsed = 0;
    this.petals = [];
    this._initPetals();
  }

  setSkin(id) {
    if (SKINS[id] && this.skinId !== id) {
      this.skinId = id;
      this._meadowCache.key = null;
      this.renderOnce();
    }
  }

  _isRomanSkin() {
    return this.skinId === 'roman-villa';
  }

  _initPetals() {
    const rng = mulberry32(7717);
    this.petals = [];
    for (let i = 0; i < 28; i++) {
      this.petals.push({
        x: (rng() - 0.5) * 1400,
        y: (rng() - 0.5) * 900,
        vx: 9 + rng() * 14,
        vy: 6 + rng() * 10,
        rot: rng() * Math.PI * 2,
        vrot: (rng() - 0.5) * 1.4,
        size: 2.5 + rng() * 2.6,
        phase: rng() * Math.PI * 2,
        colorIdx: i % 4,
      });
    }
  }

  setAssets(assets) {
    this.assets = assets;
    this.renderOnce();
  }

  setWorld(world, recenter = false) {
    this.world = world;
    this._meadowCache.key = null;
    if (recenter) this.centerCamera();
    this.renderOnce();
  }

  setAtmosphere(id) {
    if (ATMOSPHERES[id]) {
      this.atmosphereId = id;
      this.renderOnce();
    }
  }

  setPaused(paused) {
    this.paused = paused;
    if (!paused && !this.rafId) {
      this.lastTime = performance.now();
      this.start();
    }
  }

  resize() {
    const rect = this.canvas.getBoundingClientRect();
    this.vw = Math.max(320, Math.round(rect.width || window.innerWidth));
    this.vh = Math.max(320, Math.round(rect.height || window.innerHeight));
    this.dpr = Math.min((typeof window !== 'undefined' && window.devicePixelRatio) || 1, 2);
    this.canvas.width = Math.round(this.vw * this.dpr);
    this.canvas.height = Math.round(this.vh * this.dpr);
  }

  centerCamera() {
    if (!this.world) return;
    const R = this.world.radius || 10;
    const worldWidthPx = R * 2 * TILE_W;
    const worldHeightPx = R * 2 * TILE_H + 170;
    const fitX = (this.vw * 0.9) / worldWidthPx;
    const fitY = (this.vh * 0.86) / worldHeightPx;
    const isMobile = this.vw <= 520;
    const zoom = isMobile
      ? Math.max(0.46, Math.min(0.68, fitX * 1.48))
      : Math.max(0.72, Math.min(1.22, Math.min(fitX, fitY)));
    this.camera.x = 0;
    this.camera.y = isMobile ? -14 : -8;
    this.camera.zoom = zoom;
    this.camera.targetZoom = zoom;
  }

  screenToWorld(sx, sy) {
    return {
      x: (sx - this.vw * 0.5) / this.camera.zoom + this.camera.x,
      y: (sy - this.vh * 0.5) / this.camera.zoom + this.camera.y,
    };
  }

  worldToScreen(wx, wy) {
    return {
      x: (wx - this.camera.x) * this.camera.zoom + this.vw * 0.5,
      y: (wy - this.camera.y) * this.camera.zoom + this.vh * 0.5,
    };
  }

  hitTest(sx, sy) {
    for (let i = this.labelHitTargets.length - 1; i >= 0; i--) {
      const h = this.labelHitTargets[i];
      if (sx >= h.x && sx <= h.x + h.w && sy >= h.y && sy <= h.y + h.h) {
        return h.item;
      }
    }
    const w = this.screenToWorld(sx, sy);
    for (let i = this.hitTargets.length - 1; i >= 0; i--) {
      const h = this.hitTargets[i];
      if (w.x >= h.x && w.x <= h.x + h.w && w.y >= h.y && w.y <= h.y + h.h) {
        return h.item;
      }
    }
    return null;
  }

  start() {
    if (this.rafId) return;
    this.lastTime = performance.now();
    const tick = (now) => {
      if (this.paused) {
        this.rafId = null;
        return;
      }
      const dt = Math.min(0.05, Math.max(0, (now - this.lastTime) / 1000));
      this.lastTime = now;
      if (!this.reducedMotion) {
        this.stepSimulation(dt);
      }
      this.camera.zoom += (this.camera.targetZoom - this.camera.zoom) * Math.min(1, dt * 10);
      this.render(this.elapsed);
      this.rafId = requestAnimationFrame(tick);
    };
    this.rafId = requestAnimationFrame(tick);
  }

  /**
   * Advances ambient petals and grid-bound character locomotion by `dt` seconds.
   * Exposed so deterministic tests and filmstrip verifiers can advance motion cleanly.
   */
  stepSimulation(dt) {
    const safeDt = Math.max(0, Math.min(0.25, Number(dt) || 0));
    if (safeDt <= 0) return;
    this.elapsed += safeDt;
    this._updatePetals(safeDt);
    this._updateVisitors(safeDt);
  }

  _pickNextVisitorDestination(v, m) {
    const world = this.world;
    const grid = world && world.motionGrid;
    if (!grid || !grid.destinations.length) return null;

    const curTile = { gx: Math.round(v.gx), gy: Math.round(v.gy) };
    const curKey = keyOf(curTile.gx, curTile.gy);
    const stepNum = (m.stepCounter || 0) + 1;
    m.stepCounter = stepNum;

    const candidates = grid.destinations
      .filter((d) => d.key !== curKey)
      .map((d) => {
        const dist = Math.abs(d.gx - curTile.gx) + Math.abs(d.gy - curTile.gy);
        const h = hashString(`${world.seed}:${v.id}:${stepNum}:${d.key}`) % 1000;
        let score = h;
        if (d.kind === 'pavilion' || d.kind === 'teahouse' || d.kind === 'bridge') score -= 120;
        if (dist < 3) score += 400;
        // Periodically encourage returning to home pavilion or visiting Willow Room
        if (stepNum % 3 === 0 && d.gx === m.homeGx && d.gy === m.homeGy) score -= 350;
        return { d, score };
      })
      .sort((a, b) => a.score - b.score);

    for (const item of candidates) {
      const route = findMotionPath(grid, curTile, item.d);
      if (route.length >= 2) {
        return { dest: item.d, path: route };
      }
    }
    return null;
  }

  _updateVisitors(dt) {
    const world = this.world;
    if (!world || !Array.isArray(world.visitors) || !world.motionGrid) return;

    for (const v of world.visitors) {
      const m = v.motion;
      if (!m) continue;

      if (m.state === 'paused') {
        m.walkPhase = 0;
        m.pauseRemaining -= dt;
        if (m.pauseRemaining <= 0) {
          if (Array.isArray(m.path) && m.path.length >= 2 && m.waypointIdx < m.path.length - 1) {
            m.state = 'walking';
          } else {
            const nextPlan = this._pickNextVisitorDestination(v, m);
            if (nextPlan) {
              m.path = nextPlan.path;
              m.waypointIdx = 0;
              m.segProgress = 0;
              m.destLabel = nextPlan.dest.label;
              m.destGx = nextPlan.dest.gx;
              m.destGy = nextPlan.dest.gy;
              m.state = 'walking';
            } else {
              m.pauseRemaining = 2.0;
            }
          }
        }
        const ground = sampleGroundElevation(world, v.gx, v.gy);
        v.elev = ground.elev;
        m.onBridge = ground.onBridge;
        continue;
      }

      // Walking smoothly along validated walkable grid segments
      if (!Array.isArray(m.path) || m.path.length < 2) {
        m.state = 'paused';
        m.walkPhase = 0;
        m.pauseRemaining = 1.4;
        continue;
      }

      let moveBudget = m.speed * dt;
      while (moveBudget > 0 && m.waypointIdx < m.path.length - 1) {
        const a = m.path[m.waypointIdx];
        const b = m.path[m.waypointIdx + 1];
        const dgx = b.gx - a.gx;
        const dgy = b.gy - a.gy;
        const segLen = Math.max(0.001, Math.hypot(dgx, dgy));

        // Update facing cleanly from horizontal screen velocity of current segment
        const screenVx = (dgx - dgy) * HALF_W;
        if (Math.abs(screenVx) > 0.01) {
          m.facingRight = screenVx > 0;
        }

        const remainingSeg = (1 - m.segProgress) * segLen;
        if (moveBudget < remainingSeg) {
          m.segProgress += moveBudget / segLen;
          moveBudget = 0;
        } else {
          moveBudget -= remainingSeg;
          m.waypointIdx += 1;
          m.segProgress = 0;
        }
      }

      if (m.waypointIdx >= m.path.length - 1) {
        const finalPt = m.path[m.path.length - 1];
        v.gx = finalPt.gx;
        v.gy = finalPt.gy;
        m.path = [];
        m.waypointIdx = 0;
        m.segProgress = 0;
        m.state = 'paused';
        m.walkPhase = 0;
        const h = hashString(`${world.seed}:${v.id}:pause:${m.stepCounter}`) % 100;
        m.pauseRemaining = (v.state === 'working' ? 1.1 : 1.8) + (h / 100) * 1.4;
      } else {
        const a = m.path[m.waypointIdx];
        const b = m.path[m.waypointIdx + 1];
        v.gx = a.gx + (b.gx - a.gx) * m.segProgress;
        v.gy = a.gy + (b.gy - a.gy) * m.segProgress;
        m.walkPhase = (m.walkPhase + dt * m.speed * Math.PI * 2.6) % (Math.PI * 2);
      }

      const ground = sampleGroundElevation(world, v.gx, v.gy);
      v.elev = ground.elev;
      m.onBridge = ground.onBridge;
    }
  }

  stop() {
    if (this.rafId) {
      cancelAnimationFrame(this.rafId);
      this.rafId = null;
    }
  }

  renderOnce() {
    this.render(this.elapsed);
  }

  _updatePetals(dt) {
    for (const p of this.petals) {
      p.x += (p.vx + Math.sin(this.elapsed * 0.9 + p.phase) * 5) * dt;
      p.y += (p.vy + Math.cos(this.elapsed * 0.7 + p.phase) * 3) * dt;
      p.rot += p.vrot * dt;
      if (p.x > 740) p.x = -740;
      if (p.y > 480) p.y = -480;
    }
  }

  _drawIsoDiamond(ctx, cx, cy, hw, hh) {
    ctx.beginPath();
    ctx.moveTo(cx, cy - hh);
    ctx.lineTo(cx + hw, cy);
    ctx.lineTo(cx, cy + hh);
    ctx.lineTo(cx - hw, cy);
    ctx.closePath();
  }

  _drawRetainingSkirt(ctx, cx, cy, depthPx, pal) {
    const roman = this._isRomanSkin();
    const leftCol = roman ? pal.romanCliffL : pal.cliffL;
    const rightCol = roman ? pal.romanCliffR : pal.cliffR;
    const lipCol = roman ? pal.romanCliffTopLip : pal.cliffTopLip;

    ctx.fillStyle = leftCol;
    ctx.beginPath();
    ctx.moveTo(cx - HALF_W, cy);
    ctx.lineTo(cx, cy + HALF_H);
    ctx.lineTo(cx, cy + HALF_H + depthPx);
    ctx.lineTo(cx - HALF_W, cy + depthPx);
    ctx.closePath();
    ctx.fill();

    ctx.fillStyle = rightCol;
    ctx.beginPath();
    ctx.moveTo(cx + HALF_W, cy);
    ctx.lineTo(cx, cy + HALF_H);
    ctx.lineTo(cx, cy + HALF_H + depthPx);
    ctx.lineTo(cx + HALF_W, cy + depthPx);
    ctx.closePath();
    ctx.fill();

    // Subtle upper terrace coping lip (mossy rim for Kyoto, travertine cornice for Roman Villa)
    const lipH = roman ? 4.2 : 3.4;
    ctx.fillStyle = lipCol;
    ctx.beginPath();
    ctx.moveTo(cx - HALF_W, cy);
    ctx.lineTo(cx, cy + HALF_H);
    ctx.lineTo(cx, cy + HALF_H + lipH);
    ctx.lineTo(cx - HALF_W, cy + lipH);
    ctx.closePath();
    ctx.fill();

    ctx.globalAlpha = 0.78;
    ctx.beginPath();
    ctx.moveTo(cx + HALF_W, cy);
    ctx.lineTo(cx, cy + HALF_H);
    ctx.lineTo(cx, cy + HALF_H + lipH);
    ctx.lineTo(cx + HALF_W, cy + lipH);
    ctx.closePath();
    ctx.fill();
    ctx.globalAlpha = 1;

    // Terracotta / soil horizontal strata accent
    ctx.strokeStyle = roman ? 'rgba(154, 96, 62, 0.24)' : 'rgba(28, 36, 26, 0.22)';
    ctx.lineWidth = 1.0;
    ctx.beginPath();
    ctx.moveTo(cx - HALF_W, cy + depthPx * 0.56);
    ctx.lineTo(cx, cy + HALF_H + depthPx * 0.56);
    ctx.lineTo(cx + HALF_W, cy + depthPx * 0.56);
    ctx.stroke();

    ctx.strokeStyle = 'rgba(0, 0, 0, 0.14)';
    ctx.lineWidth = 0.8;
    ctx.beginPath();
    ctx.moveTo(cx, cy + HALF_H);
    ctx.lineTo(cx, cy + HALF_H + depthPx);
    ctx.stroke();
  }

  _getMeadowCanvas(world) {
    if (!world || typeof document === 'undefined') return null;
    const roman = this._isRomanSkin();
    const cacheKey = `${world.seed}:${world.radius}:${this.skinId}`;
    if (this._meadowCache.key === cacheKey && this._meadowCache.canvas) {
      return this._meadowCache;
    }

    let minX = Infinity;
    let maxX = -Infinity;
    let minY = Infinity;
    let maxY = -Infinity;
    for (const tile of world.sortedTiles) {
      const c = isoToWorld(tile.gx, tile.gy, 0);
      if (c.x - HALF_W < minX) minX = c.x - HALF_W;
      if (c.x + HALF_W > maxX) maxX = c.x + HALF_W;
      if (c.y - HALF_H < minY) minY = c.y - HALF_H;
      if (c.y + HALF_H > maxY) maxY = c.y + HALF_H;
    }

    const pad = 28;
    const ox = Math.floor(minX - pad);
    const oy = Math.floor(minY - pad);
    const w = Math.ceil(maxX - minX + pad * 2);
    const h = Math.ceil(maxY - minY + pad * 2);
    const resScale = 1.5;

    const off = document.createElement('canvas');
    off.width = Math.max(1, Math.round(w * resScale));
    off.height = Math.max(1, Math.round(h * resScale));
    const octx = off.getContext('2d');
    octx.scale(resScale, resScale);
    octx.translate(-ox, -oy);

    // Clip cleanly to the union of all island diamonds so edges stay crisp and earthy
    octx.save();
    octx.beginPath();
    const expandW = HALF_W + 0.7;
    const expandH = HALF_H + 0.7;
    for (const tile of world.sortedTiles) {
      const c = isoToWorld(tile.gx, tile.gy, 0);
      octx.moveTo(c.x, c.y - expandH);
      octx.lineTo(c.x + expandW, c.y);
      octx.lineTo(c.x, c.y + expandH);
      octx.lineTo(c.x - expandW, c.y);
      octx.closePath();
    }
    octx.clip();

    // 1. Base directional painterly sunlight wash (NW sunlit -> SE grounded shade)
    const baseGrad = octx.createLinearGradient(minX, minY, maxX, maxY);
    if (roman) {
      baseGrad.addColorStop(0, '#c8b88c');
      baseGrad.addColorStop(0.42, '#b6a97b');
      baseGrad.addColorStop(0.76, '#a59e72');
      baseGrad.addColorStop(1, '#968f67');
    } else {
      baseGrad.addColorStop(0, '#8ba468');
      baseGrad.addColorStop(0.44, '#789155');
      baseGrad.addColorStop(0.78, '#6c854d');
      baseGrad.addColorStop(1, '#617a45');
    }
    octx.fillStyle = baseGrad;
    octx.fillRect(ox, oy, w, h);

    // 2. Broad, low-frequency multi-octave watercolor / gouache tonal field (zero tile grid!)
    const rng = mulberry32((world.seed * 2654435761) ^ hashString(this.skinId));
    const washColors = roman
      ? [
          'rgba(138, 158, 96, 0.24)',
          'rgba(124, 146, 86, 0.20)',
          'rgba(218, 202, 162, 0.24)',
          'rgba(208, 186, 140, 0.20)',
          'rgba(196, 148, 106, 0.18)',
          'rgba(178, 134, 96, 0.14)',
        ]
      : [
          'rgba(162, 188, 120, 0.20)',
          'rgba(146, 174, 108, 0.18)',
          'rgba(176, 190, 120, 0.14)',
          'rgba(78, 108, 60, 0.18)',
          'rgba(66, 94, 54, 0.15)',
          'rgba(128, 158, 96, 0.16)',
        ];

    for (let i = 0; i < 30; i++) {
      const wx = minX + rng() * (maxX - minX);
      const wy = minY + rng() * (maxY - minY);
      const rx = 110 + rng() * 190;
      const ry = rx * (0.48 + rng() * 0.22);
      const col = washColors[i % washColors.length];
      octx.save();
      octx.translate(wx, wy);
      octx.scale(1, ry / rx);
      const g = octx.createRadialGradient(0, 0, rx * 0.08, 0, 0, rx);
      g.addColorStop(0, col);
      g.addColorStop(0.58, col.replace(/[\d.]+\)$/, '0.07)'));
      g.addColorStop(1, 'rgba(0,0,0,0)');
      octx.fillStyle = g;
      octx.beginPath();
      octx.arc(0, 0, rx, 0, Math.PI * 2);
      octx.fill();
      octx.restore();
    }

    // 3. Gentle sunlit hillside contour bands (soft, organic, non-periodic)
    octx.save();
    for (let i = 0; i < 6; i++) {
      const yBase = minY + (h * (i + 0.6)) / 6.5;
      octx.strokeStyle = roman
        ? i % 2 === 0
          ? 'rgba(228, 214, 176, 0.09)'
          : 'rgba(116, 132, 78, 0.08)'
        : i % 2 === 0
          ? 'rgba(182, 204, 138, 0.08)'
          : 'rgba(56, 82, 46, 0.08)';
      octx.lineWidth = 34 + rng() * 24;
      octx.lineCap = 'round';
      octx.beginPath();
      octx.moveTo(minX - 40, yBase + (rng() - 0.5) * 40);
      octx.bezierCurveTo(
        minX + w * 0.3,
        yBase - 45 + rng() * 90,
        minX + w * 0.7,
        yBase - 45 + rng() * 90,
        maxX + 40,
        yBase + (rng() - 0.5) * 40
      );
      octx.stroke();
    }
    octx.restore();

    // 4. Soft landscape feathering around water banks, stone paths, pavilions, and groves
    for (const tile of world.sortedTiles) {
      if (tile.isWaterBank && tile.type !== 'water') {
        const c = isoToWorld(tile.gx, tile.gy, 0);
        const r = 42;
        const g = octx.createRadialGradient(c.x, c.y, 4, c.x, c.y, r);
        if (roman) {
          g.addColorStop(0, 'rgba(218, 202, 166, 0.34)');
          g.addColorStop(0.6, 'rgba(206, 190, 152, 0.14)');
        } else {
          g.addColorStop(0, 'rgba(78, 108, 60, 0.28)');
          g.addColorStop(0.6, 'rgba(84, 112, 64, 0.11)');
        }
        g.addColorStop(1, 'rgba(0,0,0,0)');
        octx.fillStyle = g;
        octx.beginPath();
        octx.ellipse(c.x, c.y, r, r * 0.52, 0, 0, Math.PI * 2);
        octx.fill();
      }
      if (tile.isPath && tile.type === 'meadow') {
        const c = isoToWorld(tile.gx, tile.gy, 0);
        const r = 30;
        const g = octx.createRadialGradient(c.x, c.y, 3, c.x, c.y, r);
        if (roman) {
          g.addColorStop(0, 'rgba(214, 198, 158, 0.34)');
          g.addColorStop(1, 'rgba(214, 198, 158, 0)');
        } else {
          g.addColorStop(0, 'rgba(92, 110, 62, 0.30)');
          g.addColorStop(1, 'rgba(92, 110, 62, 0)');
        }
        octx.fillStyle = g;
        octx.beginPath();
        octx.ellipse(c.x, c.y, r, r * 0.52, 0, 0, Math.PI * 2);
        octx.fill();
      }
    }

    // Gentle sunlit clearing lift under pavilions
    for (const pav of world.pavilions) {
      const c = isoToWorld(pav.gx, pav.gy, 0);
      const r = 84;
      const g = octx.createRadialGradient(c.x, c.y, 10, c.x, c.y, r);
      g.addColorStop(0, roman ? 'rgba(232, 218, 184, 0.24)' : 'rgba(176, 198, 134, 0.16)');
      g.addColorStop(1, 'rgba(0,0,0,0)');
      octx.fillStyle = g;
      octx.beginPath();
      octx.ellipse(c.x, c.y, r, r * 0.54, 0, 0, Math.PI * 2);
      octx.fill();
    }

    // Soft canopy shadow wash under perimeter groves
    for (const tr of world.trees) {
      const c = isoToWorld(tr.gx, tr.gy, 0);
      const r = 46 * (tr.scale || 1);
      const g = octx.createRadialGradient(c.x, c.y + 4, 4, c.x, c.y + 4, r);
      g.addColorStop(0, roman ? 'rgba(76, 86, 54, 0.16)' : 'rgba(48, 70, 38, 0.16)');
      g.addColorStop(1, 'rgba(0,0,0,0)');
      octx.fillStyle = g;
      octx.beginPath();
      octx.ellipse(c.x, c.y + 4, r, r * 0.5, 0, 0, Math.PI * 2);
      octx.fill();
    }

    // 5. Delicate, sparse hand-painted botanical accents (~14% of open meadow tiles only)
    for (const tile of world.sortedTiles) {
      if (tile.type !== 'meadow' || tile.isPath || tile.occupiedBy) continue;
      if (rng() > 0.15) continue;
      const c = isoToWorld(tile.gx, tile.gy, 0);
      const px = c.x + (rng() - 0.5) * 26;
      const py = c.y + (rng() - 0.5) * 12;
      const variant = rng();

      if (variant < 0.45) {
        // Soft low-contrast moss or olive-sage pillow cushion
        octx.fillStyle = roman ? 'rgba(122, 142, 84, 0.24)' : 'rgba(104, 134, 72, 0.26)';
        octx.beginPath();
        octx.ellipse(px, py, 8 + rng() * 6, 3.6 + rng() * 2.4, (rng() - 0.5) * 0.4, 0, Math.PI * 2);
        octx.fill();
        octx.fillStyle = roman ? 'rgba(168, 178, 118, 0.20)' : 'rgba(156, 184, 112, 0.22)';
        octx.beginPath();
        octx.ellipse(px - 2, py - 1, 4.5 + rng() * 3.5, 2 + rng() * 1.4, 0, 0, Math.PI * 2);
        octx.fill();
      } else if (variant < 0.85) {
        // 3 delicate curved botanical blades
        octx.strokeStyle = roman ? 'rgba(116, 130, 74, 0.34)' : 'rgba(72, 102, 52, 0.34)';
        octx.lineWidth = 1.05;
        octx.lineCap = 'round';
        for (let b = -1; b <= 1; b++) {
          const bh = 4.5 + rng() * 3.5;
          const lean = b * 2.6 + (rng() - 0.5) * 1.6;
          octx.beginPath();
          octx.moveTo(px + b * 2.2, py);
          octx.quadraticCurveTo(px + b * 2.2 + lean * 0.4, py - bh * 0.6, px + b * 2.2 + lean, py - bh);
          octx.stroke();
        }
      } else {
        // Tiny sunlit blossom / fallen petal whisper (2-3 dots)
        const dotColor = roman
          ? rng() < 0.55
            ? 'rgba(156, 132, 184, 0.44)'
            : 'rgba(218, 150, 92, 0.42)'
          : rng() < 0.55
            ? 'rgba(242, 198, 206, 0.42)'
            : 'rgba(212, 120, 88, 0.36)';
        octx.fillStyle = dotColor;
        for (let d = 0; d < 3; d++) {
          octx.beginPath();
          octx.arc(px + (rng() - 0.5) * 10, py + (rng() - 0.5) * 5, 1.15 + rng() * 0.7, 0, Math.PI * 2);
          octx.fill();
        }
      }
    }

    octx.restore();

    this._meadowCache = { key: cacheKey, canvas: off, ox, oy, w, h };
    return this._meadowCache;
  }

  _getFeatheredSprite(item) {
    if (!item || !item.img || typeof document === 'undefined') return item;
    const cached = this._featheredCache.get(item.id);
    if (cached) return cached;

    const w = item.img.naturalWidth || item.width || 256;
    const h = item.img.naturalHeight || item.height || 128;
    const off = document.createElement('canvas');
    off.width = w;
    off.height = h;
    const octx = off.getContext('2d');
    octx.drawImage(item.img, 0, 0, w, h);

    // Feather outer 24% of diamond edge smoothly so stepping stones melt into calm painterly moss
    octx.globalCompositeOperation = 'destination-in';
    octx.save();
    octx.translate(w * 0.5, h * 0.5);
    octx.scale(1, h / Math.max(1, w));
    const r = w * 0.48;
    const grad = octx.createRadialGradient(0, 0, r * 0.50, 0, 0, r);
    grad.addColorStop(0, 'rgba(0,0,0,1)');
    grad.addColorStop(0.76, 'rgba(0,0,0,0.88)');
    grad.addColorStop(1, 'rgba(0,0,0,0)');
    octx.fillStyle = grad;
    octx.beginPath();
    octx.arc(0, 0, r, 0, Math.PI * 2);
    octx.fill();
    octx.restore();

    const wrapped = { ...item, img: off };
    this._featheredCache.set(item.id, wrapped);
    return wrapped;
  }

  _drawCanalCoping(ctx, tile, world, pal) {
    // Clean sunlit travertine canal rim along Roman aqueduct edges
    const c = isoToWorld(tile.gx, tile.gy, tile.elev);
    const night = this.atmosphereId === 'night';
    const stoneTop = night ? '#5e6b78' : this.atmosphereId === 'golden' ? '#e3c89e' : '#dfd2b8';
    const stoneEdge = night ? '#3c4956' : '#b29e7e';

    const nwDry = world.tiles.get(keyOf(tile.gx - 1, tile.gy))?.type !== 'water';
    const neDry = world.tiles.get(keyOf(tile.gx, tile.gy - 1))?.type !== 'water';
    const seDry = world.tiles.get(keyOf(tile.gx + 1, tile.gy))?.type !== 'water';
    const swDry = world.tiles.get(keyOf(tile.gx, tile.gy + 1))?.type !== 'water';

    ctx.save();
    ctx.lineCap = 'round';
    const drawEdge = (x1, y1, x2, y2) => {
      ctx.strokeStyle = stoneEdge;
      ctx.lineWidth = 4.2;
      ctx.beginPath();
      ctx.moveTo(x1, y1 + 1);
      ctx.lineTo(x2, y2 + 1);
      ctx.stroke();

      ctx.strokeStyle = stoneTop;
      ctx.lineWidth = 2.6;
      ctx.beginPath();
      ctx.moveTo(x1, y1);
      ctx.lineTo(x2, y2);
      ctx.stroke();
    };

    if (nwDry) drawEdge(c.x - HALF_W, c.y, c.x, c.y - HALF_H);
    if (neDry) drawEdge(c.x, c.y - HALF_H, c.x + HALF_W, c.y);
    if (seDry) drawEdge(c.x + HALF_W, c.y, c.x, c.y + HALF_H);
    if (swDry) drawEdge(c.x, c.y + HALF_H, c.x - HALF_W, c.y);
    ctx.restore();
  }

  _drawRomanBridge(ctx, bridge, pal) {
    // Architectural 2.5D Roman travertine & terracotta arched canal footbridge
    const c = isoToWorld(bridge.centerGx, bridge.centerGy, -0.1);
    const span = Math.max(1.85, bridge.length + 0.6);
    const isAxisX = bridge.axis === 'x';
    const dirX = isAxisX ? HALF_W : -HALF_W;
    const dirY = HALF_H;
    const perpX = isAxisX ? -HALF_W : HALF_W;
    const perpY = HALF_H;

    const halfLen = span * 0.5;
    const halfWid = 0.36;
    const archPeak = 14;
    const segments = 10;

    const ptAt = (t, wOff, zOff = 0) => {
      const arch = Math.sin(t * Math.PI) * archPeak;
      const u = (t - 0.5) * 2 * halfLen;
      return {
        x: c.x + u * dirX + wOff * perpX,
        y: c.y + u * dirY + wOff * perpY - arch - zOff,
      };
    };

    const night = this.atmosphereId === 'night';
    const travLight = night ? '#6f7882' : '#e6dac4';
    const travMid = night ? '#555f6b' : '#cfc0a5';
    const travDark = night ? '#3c4550' : '#a39175';
    const terraCap = night ? '#7d4d3a' : '#c26c48';
    const brassCap = night ? '#d9a452' : '#d6a44e';

    ctx.save();
    // Water reflection shadow
    ctx.fillStyle = `rgba(12, 30, 36, ${pal.shadowAlpha * 1.1})`;
    ctx.beginPath();
    const s0 = ptAt(0.05, -halfWid, -archPeak * 0.4);
    const s1 = ptAt(0.95, -halfWid, -archPeak * 0.4);
    const s2 = ptAt(0.95, halfWid, -archPeak * 0.4);
    const s3 = ptAt(0.05, halfWid, -archPeak * 0.4);
    ctx.moveTo(s0.x, c.y + (s0.y - c.y) * 0.5 + 8);
    ctx.lineTo(s1.x, c.y + (s1.y - c.y) * 0.5 + 8);
    ctx.lineTo(s2.x, c.y + (s2.y - c.y) * 0.5 + 8);
    ctx.lineTo(s3.x, c.y + (s3.y - c.y) * 0.5 + 8);
    ctx.closePath();
    ctx.fill();

    const drawParapet = (wSide) => {
      // Solid low travertine parapet wall
      ctx.fillStyle = travMid;
      ctx.beginPath();
      for (let i = 0; i <= segments; i++) {
        const p = ptAt(i / segments, wSide, 11);
        if (i === 0) ctx.moveTo(p.x, p.y);
        else ctx.lineTo(p.x, p.y);
      }
      for (let i = segments; i >= 0; i--) {
        const p = ptAt(i / segments, wSide, 0);
        ctx.lineTo(p.x, p.y);
      }
      ctx.closePath();
      ctx.fill();

      // Terracotta coping strip along top of parapet
      ctx.strokeStyle = terraCap;
      ctx.lineWidth = 2.4;
      ctx.beginPath();
      for (let i = 0; i <= segments; i++) {
        const p = ptAt(i / segments, wSide, 11.4);
        if (i === 0) ctx.moveTo(p.x, p.y);
        else ctx.lineTo(p.x, p.y);
      }
      ctx.stroke();

      // Travertine bollards with brass lantern finials
      for (const t of [0.06, 0.5, 0.94]) {
        const bot = ptAt(t, wSide, 0);
        const top = ptAt(t, wSide, 14.5);
        ctx.strokeStyle = travLight;
        ctx.lineWidth = 3.2;
        ctx.beginPath();
        ctx.moveTo(bot.x, bot.y);
        ctx.lineTo(top.x, top.y);
        ctx.stroke();
        ctx.fillStyle = brassCap;
        ctx.beginPath();
        ctx.arc(top.x, top.y - 1.4, 2.3, 0, Math.PI * 2);
        ctx.fill();
      }
    };

    const backSide = -halfWid;
    const frontSide = halfWid;

    drawParapet(backSide);

    // Arched stone fascia underside
    ctx.fillStyle = travDark;
    ctx.beginPath();
    for (let i = 0; i <= segments; i++) {
      const p = ptAt(i / segments, frontSide, 0);
      if (i === 0) ctx.moveTo(p.x, p.y);
      else ctx.lineTo(p.x, p.y);
    }
    for (let i = segments; i >= 0; i--) {
      const p = ptAt(i / segments, frontSide, -7);
      ctx.lineTo(p.x, p.y);
    }
    ctx.closePath();
    ctx.fill();

    // Sunlit travertine flagstone deck
    ctx.fillStyle = travLight;
    ctx.beginPath();
    for (let i = 0; i <= segments; i++) {
      const p = ptAt(i / segments, backSide, 0);
      if (i === 0) ctx.moveTo(p.x, p.y);
      else ctx.lineTo(p.x, p.y);
    }
    for (let i = segments; i >= 0; i--) {
      const p = ptAt(i / segments, frontSide, 0);
      ctx.lineTo(p.x, p.y);
    }
    ctx.closePath();
    ctx.fill();

    // Stone paving joints
    ctx.strokeStyle = 'rgba(130, 112, 86, 0.34)';
    ctx.lineWidth = 0.9;
    for (let i = 1; i < segments; i++) {
      const p1 = ptAt(i / segments, backSide, 0);
      const p2 = ptAt(i / segments, frontSide, 0);
      ctx.beginPath();
      ctx.moveTo(p1.x, p1.y);
      ctx.lineTo(p2.x, p2.y);
      ctx.stroke();
    }

    drawParapet(frontSide);
    ctx.restore();
  }

  _drawRomanLowWall(ctx, wx, wy, axis, scale, pal) {
    const night = this.atmosphereId === 'night';
    const stoneTop = night ? '#6b7580' : '#e6dac4';
    const stoneSide = night ? '#48525e' : '#c3b296';
    const terra = night ? '#7a4b3a' : '#c4724e';

    const dx = (axis === 'x' ? HALF_W : -HALF_W) * 0.7 * scale;
    const dy = HALF_H * 0.7 * scale;
    const h = 11 * scale;

    ctx.save();
    ctx.translate(wx, wy);

    // Shadow
    ctx.strokeStyle = `rgba(24, 28, 22, ${pal.shadowAlpha * 0.8})`;
    ctx.lineWidth = 5;
    ctx.beginPath();
    ctx.moveTo(-dx, -dy + 2);
    ctx.lineTo(dx, dy + 2);
    ctx.stroke();

    // Stone wall face
    ctx.fillStyle = stoneSide;
    ctx.beginPath();
    ctx.moveTo(-dx, -dy);
    ctx.lineTo(dx, dy);
    ctx.lineTo(dx, dy - h);
    ctx.lineTo(-dx, -dy - h);
    ctx.closePath();
    ctx.fill();

    // Coping cap
    ctx.strokeStyle = stoneTop;
    ctx.lineWidth = 3.2;
    ctx.beginPath();
    ctx.moveTo(-dx, -dy - h);
    ctx.lineTo(dx, dy - h);
    ctx.stroke();

    // Subtle terracotta accent trim
    ctx.strokeStyle = terra;
    ctx.lineWidth = 1.2;
    ctx.beginPath();
    ctx.moveTo(-dx, -dy - h - 1.5);
    ctx.lineTo(dx, dy - h - 1.5);
    ctx.stroke();

    ctx.restore();
  }

  _drawSprite(ctx, item, wx, wy, scale = 1, flipX = false, shadowRadius = 0, pal = null, alpha = 1) {
    if (!item || !item.img) return null;
    const drawW = (item.baseW || TILE_W) * scale;
    const ratio = (item.height || item.img.naturalHeight || 1) / Math.max(1, item.width || item.img.naturalWidth || 1);
    const drawH = drawW * ratio;
    const ax = drawW * (item.anchorRatioX ?? 0.5);
    const ay = drawH * (item.anchorRatioY ?? 0.85);

    if (shadowRadius > 0 && pal) {
      ctx.save();
      ctx.fillStyle = `rgba(18, 28, 22, ${pal.shadowAlpha})`;
      ctx.beginPath();
      ctx.ellipse(wx, wy + 2, shadowRadius, shadowRadius * 0.44, 0, 0, Math.PI * 2);
      ctx.fill();
      ctx.restore();
    }

    ctx.save();
    if (alpha < 1) ctx.globalAlpha = alpha;
    if (flipX) {
      ctx.translate(wx, wy);
      ctx.scale(-1, 1);
      ctx.drawImage(item.img, -ax, -ay, drawW, drawH);
    } else {
      ctx.drawImage(item.img, wx - ax, wy - ay, drawW, drawH);
    }
    ctx.restore();

    return { x: wx - ax, y: wy - ay, w: drawW, h: drawH };
  }

  _drawProceduralSteppingStone(ctx, wx, wy, tile, pal) {
    // Cohesive Kyoto moss-edged river stepping stones (tobi-ishi) underneath or as fallback
    const h = hashString(`${tile.gx}:${tile.gy}`);
    const mask = tile.pathMask || 0;
    const stoneColor = this.atmosphereId === 'night' ? '#4f5d66' : this.atmosphereId === 'golden' ? '#cbc0ae' : '#c7c2b6';
    const stoneRim = this.atmosphereId === 'night' ? '#2e3840' : '#8d877a';
    const stoneHi = this.atmosphereId === 'night' ? '#6d7c86' : '#e6e1d6';

    const drawStone = (ox, oy, rx, ry, rot) => {
      ctx.save();
      ctx.translate(wx + ox, wy + oy);
      ctx.rotate(rot);
      // Soft grounded shadow
      ctx.fillStyle = `rgba(22, 32, 24, ${pal.shadowAlpha * 0.8})`;
      ctx.beginPath();
      ctx.ellipse(0, 2.2, rx * 1.04, ry * 1.04, 0, 0, Math.PI * 2);
      ctx.fill();
      // Stone body
      ctx.fillStyle = stoneColor;
      ctx.strokeStyle = stoneRim;
      ctx.lineWidth = 1;
      ctx.beginPath();
      ctx.ellipse(0, 0, rx, ry, 0, 0, Math.PI * 2);
      ctx.fill();
      ctx.stroke();
      // Subtle top highlight
      ctx.fillStyle = stoneHi;
      ctx.globalAlpha = 0.55;
      ctx.beginPath();
      ctx.ellipse(-rx * 0.16, -ry * 0.18, rx * 0.52, ry * 0.42, 0, 0, Math.PI * 2);
      ctx.fill();
      ctx.restore();
    };

    // Main center stepping flagstone
    drawStone(0, 0, 12 + (h % 3), 6.2 + (h % 2), ((h % 7) - 3) * 0.05);

    // Directional connector stones toward connected neighbors so paths visually flow
    if (mask & 1) drawStone(9, -4.5, 7.5, 3.8, -0.2); // N (gy-1)
    if (mask & 4) drawStone(-9, 4.5, 7.5, 3.8, -0.2); // S (gy+1)
    if (mask & 2) drawStone(9, 4.5, 7.5, 3.8, 0.2); // E (gx+1)
    if (mask & 8) drawStone(-9, -4.5, 7.5, 3.8, 0.2); // W (gx-1)
  }

  _drawProceduralBridge(ctx, bridge, pal) {
    // Architectural 2.5D arched hinoki & vermilion Kyoto footbridge
    const c = isoToWorld(bridge.centerGx, bridge.centerGy, -0.1);
    const span = Math.max(1.8, bridge.length + 0.55);
    const isAxisX = bridge.axis === 'x';
    // Direction vector in isometric screen space
    const dirX = isAxisX ? HALF_W : -HALF_W;
    const dirY = HALF_H;
    const perpX = isAxisX ? -HALF_W : HALF_W;
    const perpY = HALF_H;

    const halfLen = span * 0.5;
    const halfWid = 0.34;
    const archPeak = 15;
    const segments = 10;

    const ptAt = (t, wOff, zOff = 0) => {
      const arch = Math.sin(t * Math.PI) * archPeak;
      const u = (t - 0.5) * 2 * halfLen;
      return {
        x: c.x + u * dirX + wOff * perpX,
        y: c.y + u * dirY + wOff * perpY - arch - zOff,
      };
    };

    const night = this.atmosphereId === 'night';
    const deckColor = night ? '#5d4736' : '#c79c6d';
    const deckDark = night ? '#3f2f23' : '#966d46';
    const railColor = night ? '#8e3d2b' : '#b8482e';
    const railTop = night ? '#b5563c' : '#d65e40';
    const capGold = night ? '#d9a452' : '#d4a24c';

    // Water reflection shadow underneath the arch
    ctx.save();
    ctx.fillStyle = `rgba(10, 32, 34, ${pal.shadowAlpha * 1.15})`;
    ctx.beginPath();
    const s0 = ptAt(0.05, -halfWid, -archPeak * 0.4);
    const s1 = ptAt(0.95, -halfWid, -archPeak * 0.4);
    const s2 = ptAt(0.95, halfWid, -archPeak * 0.4);
    const s3 = ptAt(0.05, halfWid, -archPeak * 0.4);
    ctx.moveTo(s0.x, c.y + (s0.y - c.y) * 0.5 + 8);
    ctx.lineTo(s1.x, c.y + (s1.y - c.y) * 0.5 + 8);
    ctx.lineTo(s2.x, c.y + (s2.y - c.y) * 0.5 + 8);
    ctx.lineTo(s3.x, c.y + (s3.y - c.y) * 0.5 + 8);
    ctx.closePath();
    ctx.fill();

    // Back railing first
    const drawRail = (wSide) => {
      ctx.strokeStyle = railColor;
      ctx.lineWidth = 2.6;
      ctx.beginPath();
      for (let i = 0; i <= segments; i++) {
        const p = ptAt(i / segments, wSide, 12);
        if (i === 0) ctx.moveTo(p.x, p.y);
        else ctx.lineTo(p.x, p.y);
      }
      ctx.stroke();

      ctx.strokeStyle = railTop;
      ctx.lineWidth = 1.2;
      ctx.beginPath();
      for (let i = 0; i <= segments; i++) {
        const p = ptAt(i / segments, wSide, 13);
        if (i === 0) ctx.moveTo(p.x, p.y);
        else ctx.lineTo(p.x, p.y);
      }
      ctx.stroke();

      // Posts with brass giboshi finials
      for (const t of [0.06, 0.35, 0.65, 0.94]) {
        const bot = ptAt(t, wSide, 0);
        const top = ptAt(t, wSide, 14);
        ctx.strokeStyle = railColor;
        ctx.lineWidth = 2.6;
        ctx.beginPath();
        ctx.moveTo(bot.x, bot.y);
        ctx.lineTo(top.x, top.y);
        ctx.stroke();
        ctx.fillStyle = capGold;
        ctx.beginPath();
        ctx.arc(top.x, top.y - 1.2, 2.2, 0, Math.PI * 2);
        ctx.fill();
      }
    };

    const backSide = isAxisX ? -halfWid : -halfWid;
    const frontSide = isAxisX ? halfWid : halfWid;

    drawRail(backSide);

    // Arched bridge side fascia (underside beam)
    ctx.fillStyle = deckDark;
    ctx.beginPath();
    for (let i = 0; i <= segments; i++) {
      const p = ptAt(i / segments, frontSide, 0);
      if (i === 0) ctx.moveTo(p.x, p.y);
      else ctx.lineTo(p.x, p.y);
    }
    for (let i = segments; i >= 0; i--) {
      const p = ptAt(i / segments, frontSide, -5);
      ctx.lineTo(p.x, p.y);
    }
    ctx.closePath();
    ctx.fill();

    // Hinoki plank deck surface
    ctx.fillStyle = deckColor;
    ctx.beginPath();
    for (let i = 0; i <= segments; i++) {
      const p = ptAt(i / segments, backSide, 0);
      if (i === 0) ctx.moveTo(p.x, p.y);
      else ctx.lineTo(p.x, p.y);
    }
    for (let i = segments; i >= 0; i--) {
      const p = ptAt(i / segments, frontSide, 0);
      ctx.lineTo(p.x, p.y);
    }
    ctx.closePath();
    ctx.fill();

    // Individual plank lines
    ctx.strokeStyle = 'rgba(72, 46, 24, 0.35)';
    ctx.lineWidth = 0.9;
    for (let i = 1; i < segments; i++) {
      const p1 = ptAt(i / segments, backSide, 0);
      const p2 = ptAt(i / segments, frontSide, 0);
      ctx.beginPath();
      ctx.moveTo(p1.x, p1.y);
      ctx.lineTo(p2.x, p2.y);
      ctx.stroke();
    }

    // Front railing
    drawRail(frontSide);
    ctx.restore();
  }

  _drawProceduralToroLantern(ctx, wx, wy, scale, pal) {
    const s = scale;
    const night = this.atmosphereId === 'night';
    const stone = night ? '#5f6c74' : '#a9a499';
    const stoneDark = night ? '#3c474f' : '#777268';
    const stoneLight = night ? '#7c8b94' : '#cfc9bc';

    ctx.save();
    ctx.translate(wx, wy);

    // Ground shadow
    ctx.fillStyle = `rgba(18, 28, 22, ${pal.shadowAlpha})`;
    ctx.beginPath();
    ctx.ellipse(0, 2, 11 * s, 5 * s, 0, 0, Math.PI * 2);
    ctx.fill();

    // Base pedestal
    ctx.fillStyle = stoneDark;
    ctx.beginPath();
    ctx.ellipse(0, 0, 7.5 * s, 3.6 * s, 0, 0, Math.PI * 2);
    ctx.fill();

    // Pillar shaft
    ctx.fillStyle = stone;
    ctx.fillRect(-3 * s, -15 * s, 6 * s, 15 * s);
    ctx.fillStyle = stoneDark;
    ctx.fillRect(0.5 * s, -15 * s, 2.5 * s, 15 * s);

    // Mid platform (chudai)
    ctx.fillStyle = stoneLight;
    ctx.beginPath();
    ctx.ellipse(0, -15 * s, 8 * s, 3.6 * s, 0, 0, Math.PI * 2);
    ctx.fill();

    // Firebox (hibukuro) with warm candle paper glow
    ctx.fillStyle = pal.lanternGlow > 0.4 ? '#ffcf76' : '#f4e0b2';
    ctx.fillRect(-4.5 * s, -24 * s, 9 * s, 8.5 * s);
    ctx.strokeStyle = stoneDark;
    ctx.lineWidth = 1.2;
    ctx.strokeRect(-4.5 * s, -24 * s, 9 * s, 8.5 * s);

    // Curved stone pagoda roof (kasa)
    ctx.fillStyle = stone;
    ctx.beginPath();
    ctx.moveTo(0, -32 * s);
    ctx.lineTo(12 * s, -23.5 * s);
    ctx.lineTo(0, -21 * s);
    ctx.lineTo(-12 * s, -23.5 * s);
    ctx.closePath();
    ctx.fill();
    ctx.strokeStyle = stoneDark;
    ctx.lineWidth = 0.9;
    ctx.stroke();

    // Jewel finial (hoju)
    ctx.fillStyle = stoneLight;
    ctx.beginPath();
    ctx.arc(0, -33.2 * s, 2.2 * s, 0, Math.PI * 2);
    ctx.fill();

    ctx.restore();
  }

  _drawProceduralBambooFence(ctx, wx, wy, axis, scale, pal) {
    const night = this.atmosphereId === 'night';
    const caneLight = night ? '#5d6b4c' : '#a89c68';
    const caneDark = night ? '#3e4a34' : '#7b7048';
    const twine = night ? '#222624' : '#3a342c';

    const dx = (axis === 'x' ? HALF_W : -HALF_W) * 0.72 * scale;
    const dy = HALF_H * 0.72 * scale;

    ctx.save();
    ctx.translate(wx, wy);

    // Ground shadow
    ctx.strokeStyle = `rgba(18, 28, 22, ${pal.shadowAlpha * 0.85})`;
    ctx.lineWidth = 4;
    ctx.beginPath();
    ctx.moveTo(-dx, -dy + 2);
    ctx.lineTo(dx, dy + 2);
    ctx.stroke();

    // Vertical bamboo stakes
    const stakes = 7;
    for (let i = 0; i <= stakes; i++) {
      const t = i / stakes - 0.5;
      const sx = t * 2 * dx;
      const sy = t * 2 * dy;
      const h = (i === 0 || i === stakes ? 19 : 16) * scale;
      ctx.strokeStyle = i % 2 === 0 ? caneLight : caneDark;
      ctx.lineWidth = i === 0 || i === stakes ? 3.0 : 2.1;
      ctx.beginPath();
      ctx.moveTo(sx, sy);
      ctx.lineTo(sx, sy - h);
      ctx.stroke();
    }

    // Two horizontal rails bound with black palm twine
    for (const hOff of [6.5 * scale, 13.5 * scale]) {
      ctx.strokeStyle = caneLight;
      ctx.lineWidth = 2.4;
      ctx.beginPath();
      ctx.moveTo(-dx, -dy - hOff);
      ctx.lineTo(dx, dy - hOff);
      ctx.stroke();

      for (const f of [-0.46, 0, 0.46]) {
        ctx.fillStyle = twine;
        ctx.fillRect(f * 2 * dx - 1.5, f * 2 * dy - hOff - 1.5, 3, 3);
      }
    }

    ctx.restore();
  }

  _resolveVisitorAsset(v) {
    if (!this.assets) return null;
    const roman = this._isRomanSkin();
    const hint = `${v.name || ''} ${v.title || ''} ${v.pavilionId || ''}`.toLowerCase();

    if (roman) {
      const rv = this.assets.romanVilla;
      if (!rv || rv.size === 0) return null;
      let preferred = null;
      if (hint.includes('steward') || hint.includes('willow') || hint.includes('review') || hint.includes('calm')) {
        preferred = 'visitor_roman_steward';
      } else if (hint.includes('composer') || hint.includes('architect') || hint.includes('lead') || hint.includes('frontend')) {
        preferred = 'visitor_roman_architect';
      } else if (hint.includes('archivist') || hint.includes('scholar') || hint.includes('pando') || hint.includes('doc') || hint.includes('scientist') || hint.includes('bench') || hint.includes('lab')) {
        preferred = 'visitor_roman_scholar';
      } else if (hint.includes('artisan') || hint.includes('craft') || hint.includes('foundry') || hint.includes('build')) {
        preferred = 'visitor_roman_artisan';
      }
      if (preferred && rv.get(preferred)?.img) {
        return { item: rv.get(preferred), hasLantern: preferred === 'visitor_roman_steward' };
      }
      const pool = [
        'visitor_roman_steward',
        'visitor_roman_architect',
        'visitor_roman_scholar',
        'visitor_roman_artisan',
      ]
        .map((id) => rv.get(id))
        .filter((x) => x && x.img);
      if (!pool.length) return null;
      const chosen = pool[hashString(v.id || v.name || 'roman') % pool.length];
      return { item: chosen, hasLantern: chosen.id === 'visitor_roman_steward' };
    }

    const pf = this.assets.packFlora;
    if (!pf || pf.size === 0) return null;
    let preferred = null;
    if (hint.includes('steward') || hint.includes('willow') || hint.includes('review') || hint.includes('calm')) {
      preferred = 'visitor_kyoto_steward';
    } else if (hint.includes('composer') || hint.includes('lead') || hint.includes('garden') || hint.includes('sanctuary') || hint.includes('onsen')) {
      preferred = 'visitor_kyoto_gardener';
    } else if (hint.includes('artisan') || hint.includes('craft') || hint.includes('foundry') || hint.includes('artpack')) {
      preferred = 'visitor_kyoto_artisan';
    } else if (hint.includes('archivist') || hint.includes('scholar') || hint.includes('pando') || hint.includes('doc') || hint.includes('scientist') || hint.includes('bench') || hint.includes('lab')) {
      preferred = 'visitor_kyoto_archivist';
    }
    if (preferred && pf.get(preferred)?.img) {
      return { item: pf.get(preferred), hasLantern: preferred === 'visitor_kyoto_steward' };
    }
    const pool = [
      'visitor_kyoto_steward',
      'visitor_kyoto_artisan',
      'visitor_kyoto_archivist',
      'visitor_kyoto_gardener',
    ]
      .map((id) => pf.get(id))
      .filter((x) => x && x.img);
    if (!pool.length) return null;
    const chosen = pool[hashString(v.id || v.name || 'kyoto') % pool.length];
    return { item: chosen, hasLantern: chosen.id === 'visitor_kyoto_steward' };
  }

  _drawWaterBankEdges(ctx, world, pal) {
    if (!world || !world.streamTiles || !world.streamTiles.length) return;
    const roman = this._isRomanSkin();
    const upper = roman
      ? this.assets?.romanVilla?.get('roman_canal_bank_upper')
      : this.assets?.packPaths?.get('stream_bank_upper');
    const lower = roman
      ? this.assets?.romanVilla?.get('roman_canal_bank_lower')
      : this.assets?.packPaths?.get('stream_bank_lower');

    const hasPaintedBanks = Boolean(upper && upper.img && lower && lower.img);
    if (!hasPaintedBanks) {
      if (roman) {
        for (const tile of world.streamTiles) {
          this._drawCanalCoping(ctx, tile, world, pal);
        }
      }
      return;
    }

    const sortedWater = [...world.streamTiles].sort((a, b) => (a.gx + a.gy) - (b.gx + b.gy) || a.gx - b.gx);
    const drawEdgeSprite = (item, wx, wy, drawW, flipX, alpha = 1) => {
      const ratio = (item.height || item.img.naturalHeight || 1) / Math.max(1, item.width || item.img.naturalWidth || 1);
      const drawH = drawW * ratio;
      const ax = drawW * (item.anchorRatioX ?? 0.5);
      const ay = drawH * (item.anchorRatioY ?? 0.5);
      ctx.save();
      if (alpha < 1) ctx.globalAlpha = alpha;
      if (flipX) {
        ctx.translate(wx, wy);
        ctx.scale(-1, 1);
        ctx.drawImage(item.img, -ax, -ay, drawW, drawH);
      } else {
        ctx.drawImage(item.img, wx - ax, wy - ay, drawW, drawH);
      }
      ctx.restore();
    };

    // Pass 1: Back / upper edges (NW and NE) dropping into water
    for (const tile of sortedWater) {
      const c = isoToWorld(tile.gx, tile.gy, tile.elev);
      const nwTile = world.tiles.get(keyOf(tile.gx - 1, tile.gy));
      const neTile = world.tiles.get(keyOf(tile.gx, tile.gy - 1));
      const nwDry = nwTile?.type !== 'water';
      const neDry = neTile?.type !== 'water';
      if (nwDry) {
        if (roman) {
          drawEdgeSprite(upper, c.x - HALF_W * 0.5 - 0.5, c.y - HALF_H * 0.5 - 1.5, 43, false, 0.99);
        } else {
          // Slender mossy stone bank along NW '/' edge (mirror of '\' lower strip), with lush boulder accent on open meadow bends
          drawEdgeSprite(lower, c.x - HALF_W * 0.5 - 0.8, c.y - HALF_H * 0.5 - 1.0, 44, true, 0.97);
          if (nwTile && nwTile.type === 'meadow' && !nwTile.isPath && !neDry && ((tile.gx + tile.gy) & 1) === 0) {
            drawEdgeSprite(upper, c.x - HALF_W * 0.5 - 2.0, c.y - HALF_H * 0.5 - 3.0, 36, false, 0.92);
          }
        }
      }
      if (neDry) {
        if (roman) {
          drawEdgeSprite(upper, c.x + HALF_W * 0.5 + 0.5, c.y - HALF_H * 0.5 - 1.5, 43, true, 0.99);
        } else {
          drawEdgeSprite(lower, c.x + HALF_W * 0.5 + 0.8, c.y - HALF_H * 0.5 - 1.0, 44, false, 0.97);
          if (neTile && neTile.type === 'meadow' && !neTile.isPath && !nwDry && ((tile.gx + tile.gy) & 1) === 1) {
            drawEdgeSprite(upper, c.x + HALF_W * 0.5 + 2.0, c.y - HALF_H * 0.5 - 3.0, 36, true, 0.92);
          }
        }
      }
    }

    // Pass 2: Front / lower edges (SW and SE) framing foreground water rim
    for (const tile of sortedWater) {
      const c = isoToWorld(tile.gx, tile.gy, tile.elev);
      const swDry = world.tiles.get(keyOf(tile.gx, tile.gy + 1))?.type !== 'water';
      const seDry = world.tiles.get(keyOf(tile.gx + 1, tile.gy))?.type !== 'water';
      if (swDry) {
        if (roman) {
          drawEdgeSprite(lower, c.x - HALF_W * 0.5 - 0.5, c.y + HALF_H * 0.5 + 1.0, 42, false, 0.99);
        } else {
          drawEdgeSprite(lower, c.x - HALF_W * 0.5 - 0.5, c.y + HALF_H * 0.5 + 0.8, 44, false, 0.97);
        }
      }
      if (seDry) {
        if (roman) {
          drawEdgeSprite(lower, c.x + HALF_W * 0.5 + 0.5, c.y + HALF_H * 0.5 + 1.0, 42, true, 0.99);
        } else {
          drawEdgeSprite(lower, c.x + HALF_W * 0.5 + 0.5, c.y + HALF_H * 0.5 + 0.8, 44, true, 0.97);
        }
      }
    }
  }

  _drawVisitor(ctx, v, wx, wy, timeSec, pal, lanternPositions = null) {
    const roman = this._isRomanSkin();
    const isWorking = v.state === 'working';
    const motion = v.motion || null;
    const isWalking = Boolean(motion && motion.state === 'walking' && !this.reducedMotion);
    // Crisp, grounded 1-2px upward step bounce ONLY while walking; zero idle floating/hovering!
    const stepArc = isWalking ? Math.abs(Math.sin(motion.walkPhase || 0)) : 0;
    const stepLift = -stepArc * 1.75;
    const px = wx;
    const py = wy;
    const flipX = motion ? Boolean(motion.facingRight) : (hashString(`${v.id}:dir`) & 1) === 1;

    const resolved = this._resolveVisitorAsset(v);
    if (resolved && resolved.item && resolved.item.img) {
      const item = resolved.item;
      const targetH = 38;
      const aspect = (item.width || item.img.naturalWidth || 80) / Math.max(1, item.height || item.img.naturalHeight || 190);
      const drawW = targetH * aspect;
      const drawH = targetH;
      // Foot-bottom anchor centered cleanly between both planted sandals/zori
      const footAnchorX = item.id === 'visitor_kyoto_gardener' ? 0.58 : (item.anchorRatioX ?? 0.5);
      const ax = drawW * footAnchorX;
      const ay = drawH * 0.962;

      // Grounded contact shadow pinned directly onto tile/bridge ground (px, py) — NEVER lifts!
      ctx.save();
      const shadowRad = 9.0 * (1 - stepArc * 0.08);
      const grad = ctx.createRadialGradient(px, py, 1.2, px, py, shadowRad);
      grad.addColorStop(0, `rgba(18, 26, 20, ${Math.min(0.46, pal.shadowAlpha * 1.35)})`);
      grad.addColorStop(0.62, `rgba(18, 26, 20, ${pal.shadowAlpha * 0.52})`);
      grad.addColorStop(1, 'rgba(18, 26, 20, 0)');
      ctx.fillStyle = grad;
      ctx.beginPath();
      ctx.ellipse(px, py, shadowRad, shadowRad * 0.42, 0, 0, Math.PI * 2);
      ctx.fill();

      // Painted isometric figure sprite anchored with feet directly on the contact shadow
      if (flipX) {
        ctx.translate(px, py + stepLift);
        ctx.scale(-1, 1);
        ctx.drawImage(item.img, -ax, -ay, drawW, drawH);
      } else {
        ctx.drawImage(item.img, px - ax, py + stepLift - ay, drawW, drawH);
      }
      ctx.restore();

      // Steward hand lantern emits subtle warm twilight/night halo
      if (lanternPositions && (resolved.hasLantern || (isWorking && pal.lanternGlow > 0.35))) {
        const lx = px + (flipX ? 4.5 : -4.5);
        const ly = py + stepLift - drawH * 0.44;
        lanternPositions.push({ x: lx, y: ly, r: resolved.hasLantern ? 38 : 26 });
      }

      return { x: px - ax, y: py + stepLift - ay, w: drawW, h: drawH };
    }

    // Procedural fallback ONLY when painted visitor WebP failed to load
    ctx.save();
    // Grounded contact shadow stays pinned at (px, py)
    ctx.fillStyle = `rgba(18, 28, 22, ${Math.min(0.46, pal.shadowAlpha * 1.25)})`;
    ctx.beginPath();
    ctx.ellipse(px, py, 7 * (1 - stepArc * 0.08), 3.0, 0, 0, Math.PI * 2);
    ctx.fill();

    ctx.translate(px, py + stepLift);
    if (flipX) ctx.scale(-1, 1);

    ctx.fillStyle = roman ? '#f2ead8' : v.color;
    ctx.beginPath();
    ctx.moveTo(0, -16);
    ctx.lineTo(5.8, -1);
    ctx.quadraticCurveTo(0, 1.4, -5.8, -1);
    ctx.closePath();
    ctx.fill();

    if (roman) {
      ctx.fillStyle = v.color;
      ctx.beginPath();
      ctx.moveTo(-4.2, -13);
      ctx.lineTo(4.6, -12);
      ctx.lineTo(3.2, -5);
      ctx.lineTo(-3.6, -7.5);
      ctx.closePath();
      ctx.fill();
    }

    ctx.fillStyle = '#f2dec2';
    ctx.beginPath();
    ctx.arc(0, -18.5, 3.2, 0, Math.PI * 2);
    ctx.fill();

    if (!roman) {
      ctx.fillStyle = this.atmosphereId === 'night' ? '#8c7758' : '#d6ba88';
      ctx.beginPath();
      ctx.moveTo(0, -23.5);
      ctx.lineTo(7.5, -18.8);
      ctx.lineTo(-7.5, -18.8);
      ctx.closePath();
      ctx.fill();
    } else {
      ctx.fillStyle = '#4a382c';
      ctx.beginPath();
      ctx.arc(0, -19.5, 3.1, Math.PI, Math.PI * 2);
      ctx.fill();
    }

    ctx.restore();
    return { x: px - 12, y: py + stepLift - 26, w: 24, h: 30 };
  }

  _drawMotionGridOverlay(ctx, world) {
    const grid = world && world.motionGrid;
    if (!grid || !grid.cells) return;

    ctx.save();
    for (const tile of world.sortedTiles) {
      const cell = grid.cells.get(keyOf(tile.gx, tile.gy));
      if (!cell || cell.surface === 'bridge') continue;
      const c = isoToWorld(tile.gx, tile.gy, tile.elev || 0);
      this._drawIsoDiamond(ctx, c.x, c.y, HALF_W - 1.2, HALF_H - 0.6);

      if (cell.walkable && cell.reachable) {
        if (cell.surface === 'courtyard') {
          ctx.fillStyle = 'rgba(46, 204, 113, 0.30)';
          ctx.strokeStyle = 'rgba(24, 148, 78, 0.85)';
          ctx.lineWidth = 1.0;
        } else {
          ctx.fillStyle = 'rgba(46, 204, 113, 0.40)';
          ctx.strokeStyle = 'rgba(20, 142, 74, 0.92)';
          ctx.lineWidth = 1.15;
        }
        ctx.fill();
        ctx.stroke();
      } else {
        const isHardBlock = cell.reason !== 'lawn';
        if (cell.reason === 'water') {
          ctx.fillStyle = 'rgba(220, 56, 68, 0.34)';
          ctx.strokeStyle = 'rgba(182, 34, 46, 0.72)';
          ctx.lineWidth = 0.9;
        } else if (cell.reason === 'building') {
          ctx.fillStyle = 'rgba(232, 76, 60, 0.34)';
          ctx.strokeStyle = 'rgba(178, 38, 32, 0.78)';
          ctx.lineWidth = 0.95;
        } else if (isHardBlock) {
          ctx.fillStyle = 'rgba(232, 92, 60, 0.30)';
          ctx.strokeStyle = 'rgba(182, 54, 34, 0.70)';
          ctx.lineWidth = 0.9;
        } else {
          ctx.fillStyle = 'rgba(210, 68, 68, 0.11)';
          ctx.strokeStyle = 'rgba(186, 56, 56, 0.24)';
          ctx.lineWidth = 0.6;
        }
        ctx.fill();
        ctx.stroke();
      }
    }

    // Highlight named walkable POI destinations
    for (const dest of grid.destinations || []) {
      const c = isoToWorld(dest.gx, dest.gy, sampleGroundElevation(world, dest.gx, dest.gy).elev);
      ctx.strokeStyle = 'rgba(255, 224, 102, 0.95)';
      ctx.lineWidth = 1.4;
      ctx.beginPath();
      ctx.ellipse(c.x, c.y, 6, 3, 0, 0, Math.PI * 2);
      ctx.stroke();
    }
    ctx.restore();
  }

  _drawVisitorPathsOverlay(ctx, world) {
    if (!world || !Array.isArray(world.visitors)) return;
    ctx.save();

    // Draw elevated walkable bridge cells cleanly on top of painted bridge decks in ?grid=1 mode
    const grid = world.motionGrid;
    if (grid && grid.cells) {
      for (const cell of grid.cells.values()) {
        if (cell.surface !== 'bridge' || !cell.walkable) continue;
        const c = isoToWorld(cell.gx, cell.gy, cell.elev || 0);
        this._drawIsoDiamond(ctx, c.x, c.y, HALF_W * 0.72, HALF_H * 0.72);
        ctx.fillStyle = 'rgba(14, 224, 196, 0.36)';
        ctx.strokeStyle = 'rgba(6, 128, 116, 0.95)';
        ctx.lineWidth = 1.3;
        ctx.fill();
        ctx.stroke();

        ctx.fillStyle = '#042a26';
        ctx.font = '700 8.5px "Inter", system-ui, sans-serif';
        ctx.textAlign = 'center';
        ctx.textBaseline = 'middle';
        ctx.fillText(`z+${cell.elev.toFixed(1)}`, c.x, c.y);
      }
    }

    for (const v of world.visitors) {
      const m = v.motion;
      if (!m) continue;
      const curPos = isoToWorld(v.gx, v.gy, v.elev || 0);

      if (Array.isArray(m.path) && m.path.length >= 2 && m.waypointIdx < m.path.length - 1) {
        ctx.strokeStyle = '#ffeb55';
        ctx.lineWidth = 2.2;
        ctx.lineCap = 'round';
        ctx.lineJoin = 'round';
        ctx.setLineDash([5, 4]);
        ctx.beginPath();
        ctx.moveTo(curPos.x, curPos.y);
        for (let i = m.waypointIdx + 1; i < m.path.length; i++) {
          const prev = i === m.waypointIdx + 1 ? { gx: v.gx, gy: v.gy } : m.path[i - 1];
          const wp = m.path[i];
          // Sample mid-point too so bridge arch trajectories visibly curve over bridges
          const midGx = (prev.gx + wp.gx) * 0.5;
          const midGy = (prev.gy + wp.gy) * 0.5;
          const midP = isoToWorld(midGx, midGy, sampleGroundElevation(world, midGx, midGy).elev);
          const wpP = isoToWorld(wp.gx, wp.gy, sampleGroundElevation(world, wp.gx, wp.gy).elev);
          ctx.lineTo(midP.x, midP.y);
          ctx.lineTo(wpP.x, wpP.y);
        }
        ctx.stroke();
        ctx.setLineDash([]);

        const last = m.path[m.path.length - 1];
        const endP = isoToWorld(last.gx, last.gy, sampleGroundElevation(world, last.gx, last.gy).elev);
        ctx.fillStyle = '#ffeb55';
        ctx.strokeStyle = '#1b241e';
        ctx.lineWidth = 1.2;
        ctx.beginPath();
        ctx.arc(endP.x, endP.y, 3.6, 0, Math.PI * 2);
        ctx.fill();
        ctx.stroke();
      }

      // Crisp foot-contact anchor marker right on the contact shadow
      ctx.fillStyle = '#00f5b8';
      ctx.strokeStyle = '#08241d';
      ctx.lineWidth = 1.1;
      ctx.beginPath();
      ctx.arc(curPos.x, curPos.y, 2.8, 0, Math.PI * 2);
      ctx.fill();
      ctx.stroke();
    }
    ctx.restore();
  }

  _drawMotionGridLegend(ctx, world) {
    const stats = world?.motionGrid?.stats;
    if (!stats) return;
    ctx.save();
    const text = `Motion Grid (?grid=1) · Walkable ${stats.reachable} · Bridges ${stats.bridges} · Blocked ${stats.total - stats.reachable}`;
    ctx.font = '600 11px "Inter", system-ui, sans-serif';
    const tw = ctx.measureText(text).width;
    const w = Math.ceil(tw + 26);
    const h = 26;
    const x = Math.max(12, this.vw - w - 14);
    const y = Math.max(12, this.vh - h - 14);
    ctx.fillStyle = 'rgba(18, 28, 24, 0.88)';
    ctx.strokeStyle = 'rgba(46, 204, 113, 0.65)';
    ctx.lineWidth = 1;
    ctx.beginPath();
    ctx.roundRect(x, y, w, h, 8);
    ctx.fill();
    ctx.stroke();

    ctx.fillStyle = '#2ecc71';
    ctx.beginPath();
    ctx.arc(x + 11, y + h * 0.5, 4, 0, Math.PI * 2);
    ctx.fill();

    ctx.fillStyle = '#f2faf5';
    ctx.textBaseline = 'middle';
    ctx.fillText(text, x + 20, y + h * 0.5 + 0.5);
    ctx.restore();
  }

  _resolveGroundTileAsset(tile) {
    if (!this.assets) return null;
    const roman = this._isRomanSkin();
    const rv = this.assets.romanVilla;

    if (tile.type === 'water') {
      if (roman && rv && rv.get('water')) {
        return { item: rv.get('water'), flipX: false };
      }
      if (tile.waterVariant === 'pond_koi_lily') {
        return {
          item: this.assets.pickSemantic(['pond_koi_lily', 'water_koi_lily'], ['pond_koi', 'water_koi'], ['water']),
          flipX: false,
        };
      }
      return {
        item: this.assets.pickSemantic(['stream_water', 'water_koi'], ['water_ripple'], ['water']),
        flipX: false,
      };
    }
    if (tile.type === 'sand') {
      if (roman) {
        const plaza = (rv && rv.get('plaza')) || this.assets.get('plaza');
        if (plaza) return { item: plaza, flipX: false };
      }
      const pref =
        tile.sandVariant === 'sand_raked_ripple'
          ? ['sand_raked_ripple', 'sand_raked_nw_se']
          : ['sand_raked_nw_se', 'sand_raked_straight'];
      return {
        item: this.assets.pickSemantic(pref, ['sand_raked', 'karesansui'], ['plaza']),
        flipX: false,
      };
    }
    // Meadow tiles are rendered by the calm painterly meadow canvas (zero noisy grid tiles)
    return null;
  }

  _resolvePathOverlayAsset(tile) {
    if (!this.assets) return null;
    const roman = this._isRomanSkin();
    const rv = this.assets.romanVilla;

    if (roman) {
      const h = hashString(`${tile.gx}:${tile.gy}`);
      const key = h % 2 === 0 ? 'path_flagstone_a' : 'path_flagstone_b';
      const hit = (rv && rv.get(key)) || this.assets.get(key);
      return hit ? { item: hit, isPack: false, isRomanFlagstone: true, flipX: (h & 4) !== 0 } : null;
    }

    const mask = tile.pathMask || 0;
    const popCount = ((mask & 1) ? 1 : 0) + ((mask & 2) ? 1 : 0) + ((mask & 4) ? 1 : 0) + ((mask & 8) ? 1 : 0);

    // Check Pack A exact directional stepping-stone & slate flagstone tiles first
    const pp = this.assets.packPaths;
    if (pp && pp.size > 0) {
      // Courtyard threshold / pavilion doorstep promenade uses aged Kyoto slate flagstone
      if (tile.type === 'sand' && pp.get('path_cobble_mossy')) {
        return { item: pp.get('path_cobble_mossy'), isPack: true, feather: false, flipX: false };
      }
      if (popCount >= 3 && pp.get('path_stepping_junction')) {
        return { item: pp.get('path_stepping_junction'), isPack: true, feather: true, flipX: false };
      }
      // Mask bits: 1=NE(gy-1), 2=SE(gx+1), 4=SW(gy+1), 8=NW(gx-1)
      if ((mask === 10 || mask === 2 || mask === 8) && pp.get('path_stepping_nw_se')) {
        return { item: pp.get('path_stepping_nw_se'), isPack: true, feather: true, flipX: false };
      }
      if ((mask === 5 || mask === 1 || mask === 4) && pp.get('path_stepping_ne_sw')) {
        return { item: pp.get('path_stepping_ne_sw'), isPack: true, feather: true, flipX: false };
      }
      if (mask === 9 && pp.get('path_stepping_corner_n')) {
        return { item: pp.get('path_stepping_corner_n'), isPack: true, feather: true, flipX: false };
      }
      if (mask === 3 && pp.get('path_stepping_corner_e')) {
        return { item: pp.get('path_stepping_corner_e'), isPack: true, feather: true, flipX: false };
      }
      if (mask === 12 && pp.get('path_stepping_corner_e')) {
        return { item: pp.get('path_stepping_corner_e'), isPack: true, feather: true, flipX: true };
      }
      if (pp.get('path_stepping_junction')) {
        return { item: pp.get('path_stepping_junction'), isPack: true, feather: true, flipX: false };
      }
    }

    const h = hashString(`${tile.gx}:${tile.gy}`);
    const baseHit = this.assets.get(h % 2 === 0 ? 'path_flagstone_a' : 'path_flagstone_b');
    return baseHit ? { item: baseHit, isPack: false, feather: false, flipX: false } : null;
  }

  _resolveBridgeAsset(bridge) {
    if (!this.assets) return null;
    if (this._isRomanSkin()) {
      const rv = this.assets.romanVilla;
      if (rv && rv.size > 0) {
        const exactId = bridge.axis === 'x' ? 'roman_bridge_nw_se' : 'roman_bridge_ne_sw';
        const exact = rv.get(exactId);
        if (exact && exact.img) return { item: exact, flipX: false };
        const alt = rv.get('roman_bridge_ne_sw') || rv.get('roman_bridge_nw_se');
        if (alt && alt.img) return { item: alt, flipX: bridge.axis === 'x' };
      }
      return null;
    }
    if (bridge.style === 'stepping_stones') {
      const stones = this.assets.packPaths.get('water_stepping_stones');
      if (stones && stones.img) {
        return { item: stones, flipX: bridge.axis === 'y' };
      }
    }
    const exactId = bridge.axis === 'x' ? 'bridge_arch_nw_se' : 'bridge_arch_ne_sw';
    const exact = this.assets.packPaths.get(exactId);
    if (exact && exact.img) return { item: exact, flipX: false };
    const fallback = this.assets.pickSemantic([], ['bridge_arch', 'bridge_hinoki', 'bridge_'], []);
    return fallback ? { item: fallback, flipX: false } : null;
  }

  _resolveTreeAsset(tree) {
    if (!this.assets) return null;
    if (this._isRomanSkin()) {
      const rv = this.assets.romanVilla;
      const h = hashString(tree.id || `${tree.gx}:${tree.gy}`);
      const romanChoices = [
        rv && rv.get('grove_cypress'),
        rv && rv.get('grove_trees'),
        this.assets.get('tree_stone_pine'),
        rv && rv.get('grove_small'),
        this.assets.get('tree_courtyard_oak'),
      ].filter((x) => x && x.img);
      if (tree.kind === 'tree_weeping_willow') {
        return (rv && rv.get('grove_cypress')) || this.assets.get('tree_stone_pine') || romanChoices[0] || null;
      }
      if (romanChoices.length) {
        return romanChoices[h % romanChoices.length];
      }
      return this.assets.get('grove_cypress') || this.assets.get('tree_stone_pine');
    }

    if (tree.kind === 'tree_bamboo_grove') {
      return this.assets.pickSemantic(
        ['flora_bamboo_grove', 'bamboo_grove', 'tree_bamboo', 'bamboo_cluster'],
        ['flora_bamboo', 'bamboo_grove'],
        ['grove_cypress', 'grove_trees', 'tree_stone_pine']
      );
    }
    if (tree.kind === 'tree_sakura') {
      return this.assets.pickSemantic(
        ['flora_sakura_blossom', 'tree_sakura', 'sakura_tree', 'cherry_blossom'],
        ['flora_sakura', 'sakura', 'cherry'],
        ['tree_red_maple', 'tree_autumn_maple_gold']
      );
    }
    if (tree.kind === 'tree_red_maple') {
      return this.assets.pickSemantic(['maple_crimson', 'tree_maple_crimson'], [], ['tree_red_maple']);
    }
    if (tree.kind === 'tree_weeping_willow') {
      return this.assets.pickSemantic(['willow_weeping', 'tree_willow'], [], ['tree_weeping_willow']);
    }
    return this.assets.pickSemantic([tree.kind], [], [tree.kind, 'tree_stone_pine']);
  }

  _resolvePropAsset(prop) {
    if (!this.assets) return null;
    if (this._isRomanSkin()) {
      const rv = this.assets.romanVilla;
      if (prop.kind === 'torii_gate' || prop.kind === 'tsukubai_basin' || prop.kind === 'bridge_post') {
        return { skip: true };
      }
      if (prop.kind === 'toro_lantern' || prop.kind === 'wooden_bench') {
        return (rv && rv.get('roman_low_wall_lantern')) || this.assets.get('roman_low_wall_lantern');
      }
      if (prop.kind === 'bamboo_fence') {
        const wallId = prop.axis === 'x' ? 'roman_wall_nw' : 'roman_wall_ne';
        const wall = rv && rv.get(wallId);
        if (wall && wall.img) return wall;
        return null; // Fallback to _drawRomanLowWall only if WebP failed to load
      }
      if (prop.kind === 'azalea_cluster') {
        const h = hashString(prop.id || `${prop.gx}:${prop.gy}`);
        const key = h % 2 === 0 ? 'wildflowers_lavender' : 'wildflowers_warm';
        return (rv && rv.get(key)) || this.assets.get(key);
      }
      if (prop.kind === 'river_boulder' || prop.kind === 'zen_boulder') {
        return this.assets.get('rock_garden_stones') || this.assets.get('rock_mossy_outcrop');
      }
      return this.assets.get(prop.kind);
    }

    if (prop.kind === 'toro_lantern') {
      return this.assets.pickSemantic(
        ['prop_toro_lantern', 'lantern_toro', 'stone_lantern', 'toro_lantern', 'lantern_stone'],
        ['prop_toro', 'lantern_toro', 'toro_lantern'],
        []
      );
    }
    if (prop.kind === 'bamboo_fence') {
      const prefs =
        prop.axis === 'x'
          ? ['prop_bamboo_fence_nw', 'fence_bamboo_ew', 'bamboo_fence_ew', 'fence_bamboo']
          : ['prop_bamboo_fence_ne', 'fence_bamboo_ns', 'bamboo_fence_ns', 'fence_bamboo'];
      return this.assets.pickSemantic(prefs, ['prop_bamboo_fence', 'fence_bamboo', 'bamboo_fence'], []);
    }
    if (prop.kind === 'tsukubai_basin') {
      return this.assets.pickSemantic(['prop_tsukubai_basin', 'tsukubai_basin'], ['tsukubai'], ['rock_garden_stones']);
    }
    if (prop.kind === 'wooden_bench') {
      return this.assets.pickSemantic(['prop_wooden_bench', 'wooden_bench'], ['bench'], []);
    }
    if (prop.kind === 'torii_gate') {
      return this.assets.pickSemantic(['prop_torii_cedar_gate', 'torii_cedar_gate'], ['torii'], []);
    }
    if (prop.kind === 'bridge_post') {
      return this.assets.pickSemantic(['prop_stone_bridge_post', 'stone_bridge_post'], ['bridge_post'], ['rock_garden_stones']);
    }
    if (prop.kind === 'azalea_cluster') {
      return this.assets.pickSemantic(
        ['flora_azalea_moss_cluster', 'azalea_moss_cluster'],
        ['azalea'],
        ['moss_cushion_patch']
      );
    }
    if (prop.kind === 'river_boulder') {
      return this.assets.pickSemantic(
        ['boulder_mossy', 'rock_river'],
        ['boulder_mossy'],
        ['rock_mossy_outcrop']
      );
    }
    if (prop.kind === 'zen_boulder') {
      return this.assets.pickSemantic(
        ['zen_boulder_cluster', 'zen_boulder', 'rock_zen', 'karesansui_rock'],
        ['zen_boulder', 'zen_rock'],
        ['rock_garden_stones', 'rock_mossy_outcrop']
      );
    }
    return this.assets.get(prop.kind);
  }

  _resolvePavilionAsset(pav) {
    if (!this.assets) return null;
    if (this._isRomanSkin()) {
      const rv = this.assets.romanVilla;
      if (rv && rv.size > 0) {
        if (pav.kind === 'room') {
          if (pav.isHero && rv.get('b14')) return rv.get('b14');
          const roomPool = ['b13', 'b08', 'b14'].map((id) => rv.get(id)).filter(Boolean);
          if (roomPool.length) return roomPool[hashString(pav.id || pav.name) % roomPool.length];
        }
        const bySprite = {
          k01: 'b01',
          k02: 'b02',
          k03: 'b03',
          k04: 'b04',
          k05: 'b06',
          k06: 'b11',
        };
        const mappedId = bySprite[pav.spriteId];
        if (mappedId && rv.get(mappedId)) return rv.get(mappedId);
        const pool = ['b01', 'b02', 'b03', 'b04', 'b06', 'b11', 'b08', 'b10', 'b13', 'b14']
          .map((id) => rv.get(id))
          .filter(Boolean);
        if (pool.length) return pool[hashString(pav.id || pav.name) % pool.length];
      }
    }
    if (pav.isHero) {
      return this.assets.pickSemantic(
        pav.preferredPackIds || [],
        ['willow_room', 'tea_pavilion', 'pavilion_willow'],
        [pav.spriteId || 'k03', 'k03']
      );
    }
    return this.assets.pickSemantic(pav.preferredPackIds || [], [], [pav.spriteId || 'k01', 'k01']);
  }

  render(timeSec = 0) {
    const ctx = this.ctx;
    const pal = ATMOSPHERES[this.atmosphereId] || ATMOSPHERES.day;
    const roman = this._isRomanSkin();
    const world = this.world;

    ctx.save();
    ctx.setTransform(this.dpr, 0, 0, this.dpr, 0, 0);

    // Soft atmospheric sky backdrop
    const skyGrad = ctx.createLinearGradient(0, 0, 0, this.vh);
    skyGrad.addColorStop(0, roman ? pal.romanSkyTop : pal.skyTop);
    skyGrad.addColorStop(0.55, roman ? pal.romanSkyMid : pal.skyMid);
    skyGrad.addColorStop(1, roman ? pal.romanSkyBot : pal.skyBot);
    ctx.fillStyle = skyGrad;
    ctx.fillRect(0, 0, this.vw, this.vh);

    // Subtle horizon mountain / hillside mist silhouette behind the estate
    ctx.save();
    ctx.fillStyle = roman ? pal.romanMistColor : pal.mistColor;
    ctx.beginPath();
    ctx.moveTo(0, this.vh * 0.48);
    ctx.quadraticCurveTo(this.vw * 0.22, this.vh * 0.34, this.vw * 0.48, this.vh * 0.43);
    ctx.quadraticCurveTo(this.vw * 0.76, this.vh * 0.32, this.vw, this.vh * 0.44);
    ctx.lineTo(this.vw, this.vh);
    ctx.lineTo(0, this.vh);
    ctx.closePath();
    ctx.fill();
    ctx.restore();

    if (!world) {
      ctx.restore();
      return;
    }

    // Apply camera transform
    ctx.save();
    ctx.translate(this.vw * 0.5, this.vh * 0.5);
    ctx.scale(this.camera.zoom, this.camera.zoom);
    ctx.translate(-this.camera.x, -this.camera.y);

    // -----------------------------------------------------------------------
    // LAYER 0: Retaining Terrace Skirt + Calm Painterly Meadow + Water & Plaza
    // -----------------------------------------------------------------------
    for (const tile of world.sortedTiles) {
      if (tile.isEdge || tile.gx === world.radius || tile.gy === world.radius) {
        const hasFrontRight = world.tiles.has(keyOf(tile.gx + 1, tile.gy));
        const hasFrontLeft = world.tiles.has(keyOf(tile.gx, tile.gy + 1));
        if (!hasFrontRight || !hasFrontLeft) {
          const c = isoToWorld(tile.gx, tile.gy, 0);
          this._drawRetainingSkirt(ctx, c.x, c.y, 17, pal);
        }
      }
    }

    // Smooth, low-frequency painterly meadow canvas (replaces noisy grid-stamped grass!)
    const meadow = this._getMeadowCanvas(world);
    if (meadow && meadow.canvas) {
      ctx.drawImage(meadow.canvas, meadow.ox, meadow.oy, meadow.w, meadow.h);
    }

    for (const tile of world.sortedTiles) {
      const c = isoToWorld(tile.gx, tile.gy, tile.elev);

      if (tile.type === 'water' || tile.type === 'sand') {
        const resolvedGround = this._resolveGroundTileAsset(tile);
        const groundAsset = resolvedGround ? resolvedGround.item : null;
        if (groundAsset && groundAsset.img) {
          const drawW = TILE_W + 1.8;
          const scale = drawW / groundAsset.width;
          const drawH = groundAsset.height * scale;
          const ax = drawW * (groundAsset.anchorRatioX ?? 0.5);
          const ay = drawH * (groundAsset.anchorRatioY ?? 0.5);
          if (resolvedGround.flipX) {
            ctx.save();
            ctx.translate(c.x, c.y);
            ctx.scale(-1, 1);
            ctx.drawImage(groundAsset.img, -ax, -ay, drawW, drawH);
            ctx.restore();
          } else {
            ctx.drawImage(groundAsset.img, c.x - ax, c.y - ay, drawW, drawH);
          }
        } else {
          this._drawIsoDiamond(ctx, c.x, c.y, HALF_W + 0.5, HALF_H + 0.5);
          ctx.fillStyle = tile.type === 'water' ? '#2a8b86' : roman ? '#e4d8be' : '#ded8c9';
          ctx.fill();
        }

        // Subtle karesansui raked lines on sand courtyard tiles only when using Kyoto base fallback
        if (!roman && tile.type === 'sand' && (!groundAsset || groundAsset.source === 'base')) {
          ctx.save();
          ctx.strokeStyle =
            this.atmosphereId === 'night'
              ? 'rgba(180, 198, 212, 0.14)'
              : 'rgba(138, 126, 106, 0.24)';
          ctx.lineWidth = 0.85;
          for (let r = -2; r <= 2; r++) {
            const off = r * 4.2;
            ctx.beginPath();
            ctx.moveTo(c.x - 14 + off * 0.5, c.y - 7 + off * 0.25);
            ctx.lineTo(c.x + 14 + off * 0.5, c.y + 7 + off * 0.25);
            ctx.stroke();
          }
          ctx.restore();
        }

        // Subtle water tint and soft radial water caustic sheen
        if (tile.type === 'water') {
          ctx.save();
          this._drawIsoDiamond(ctx, c.x, c.y, HALF_W, HALF_H);
          ctx.fillStyle = pal.waterTint;
          ctx.fill();

          const shimmerPhase = Math.sin(timeSec * 1.25 + tile.gx * 0.9 + tile.gy * 0.7);
          if (shimmerPhase > 0.25) {
            const rad = 12 + shimmerPhase * 5;
            const g = ctx.createRadialGradient(c.x, c.y, 1, c.x, c.y, rad);
            g.addColorStop(0, pal.waterShimmer);
            g.addColorStop(1, 'rgba(255, 255, 255, 0)');
            ctx.globalAlpha = (shimmerPhase - 0.25) * 0.34;
            ctx.fillStyle = g;
            ctx.beginPath();
            ctx.ellipse(c.x, c.y, rad, rad * 0.45, 0, 0, Math.PI * 2);
            ctx.fill();
          }
          ctx.restore();
        }
      }

      // Optional crisp isometric grid overlay
      if (this.showGrid) {
        ctx.save();
        this._drawIsoDiamond(ctx, c.x, c.y, HALF_W, HALF_H);
        ctx.strokeStyle =
          this.atmosphereId === 'night'
            ? 'rgba(220, 190, 140, 0.18)'
            : 'rgba(46, 58, 48, 0.14)';
        ctx.lineWidth = 0.75;
        ctx.stroke();
        ctx.restore();
      }
    }

    // Painted mossy stone (Kyoto) or weathered travertine (Roman) stream & canal banks
    this._drawWaterBankEdges(ctx, world, pal);

    // Subtle sunlit surface ripple glints over painted koi tiles (zero flat oval fish!)
    if (!roman && !this.reducedMotion) {
      for (const koi of world.koiFish) {
        const phase = (timeSec * 0.42 + koi.phase) % (Math.PI * 2);
        const pulse = Math.sin(phase);
        if (pulse <= 0.1) continue;
        const p = isoToWorld(koi.gx, koi.gy, 0.02);
        const rad = 4.5 + (1 - pulse) * 7;
        ctx.save();
        ctx.strokeStyle = pal.waterShimmer;
        ctx.globalAlpha = pulse * 0.22;
        ctx.lineWidth = 0.85;
        ctx.beginPath();
        ctx.ellipse(p.x, p.y, rad, rad * 0.48, 0, 0, Math.PI * 2);
        ctx.stroke();
        ctx.restore();
      }
    }

    // -----------------------------------------------------------------------
    // LAYER 1: Ground Overlays (Rock Paths, Flagstones, Sparse Wildflowers)
    // -----------------------------------------------------------------------
    if (this.showPaths) {
      for (const tile of world.sortedTiles) {
        if (!tile.isPath || tile.type === 'water') continue;
        // Skip stamping rustic flagstones inside the inlaid travertine Roman plaza
        if (roman && tile.type === 'sand') continue;
        const c = isoToWorld(tile.gx, tile.gy, tile.elev);
        const resolved = this._resolvePathOverlayAsset(tile);
        if (resolved && resolved.isRomanFlagstone) {
          this._drawSprite(ctx, resolved.item, c.x, c.y + 1, 0.90, Boolean(resolved.flipX), 0, null, 0.94);
        } else if (resolved && resolved.isPack) {
          const drawItem = resolved.feather ? this._getFeatheredSprite(resolved.item) : resolved.item;
          this._drawSprite(ctx, drawItem, c.x, c.y, 1.0, Boolean(resolved.flipX), 0, null, 0.96);
        } else {
          if (resolved && resolved.item) {
            this._drawSprite(
              ctx,
              resolved.item,
              c.x,
              c.y + 1,
              0.84,
              (tile.gx + tile.gy) % 2 === 0,
              0,
              null,
              0.78
            );
          }
          this._drawProceduralSteppingStone(ctx, c.x, c.y, tile, pal);
        }
      }
    }

    // Sparse moss cushions (Kyoto) or lavender & warm wildflower clusters (Roman Villa)
    for (const decal of world.groundDecals) {
      const c = isoToWorld(decal.gx, decal.gy, 0);
      let item = null;
      if (roman) {
        const rk = decal.romanKind || 'wildflowers_lavender';
        item = (this.assets && this.assets.romanVilla && this.assets.romanVilla.get(rk)) || (this.assets && this.assets.get(rk));
      } else if (decal.kind !== 'meadow_grass_tuft') {
        item = this.assets ? this.assets.get(decal.kind) : null;
      }
      if (item) {
        this._drawSprite(ctx, item, c.x, c.y + 2, decal.scale, decal.flipX, 0, null, roman ? 0.86 : 0.78);
      }
    }

    // Optional walkability & motion debug grid (?grid=1)
    if (this.showMotionGrid) {
      this._drawMotionGridOverlay(ctx, world);
    }

    // -----------------------------------------------------------------------
    // LAYER 2: Depth-Sorted 2.5D Vertical Entities (Zero Z-Fighting!)
    // -----------------------------------------------------------------------
    const drawables = [];

    for (const br of world.bridges) {
      drawables.push({
        type: 'bridge',
        depth: br.centerGx + br.centerGy + 0.16,
        item: br,
      });
    }

    for (const prop of world.props) {
      drawables.push({
        type: 'prop',
        depth: prop.gx + prop.gy + (prop.kind === 'toro_lantern' ? 0.14 : 0.06),
        item: prop,
      });
    }

    for (const tree of world.trees) {
      drawables.push({
        type: 'tree',
        depth: tree.gx + tree.gy + 0.22,
        item: tree,
      });
    }

    for (const pav of world.pavilions) {
      drawables.push({
        type: 'pavilion',
        depth: pav.gx + pav.gy + 0.28,
        item: pav,
      });
    }

    for (const vis of world.visitors) {
      const ground = sampleGroundElevation(world, vis.gx, vis.gy);
      const onBridge = (vis.motion && vis.motion.onBridge) || ground.onBridge;
      const baseDepth = vis.gx + vis.gy + 0.12;
      const depth = onBridge
        ? Math.max(baseDepth, onBridge.centerGx + onBridge.centerGy + 0.30)
        : baseDepth;
      drawables.push({
        type: 'visitor',
        depth,
        item: vis,
      });
    }

    drawables.sort((a, b) => a.depth - b.depth);

    this.hitTargets = [];
    this.labelHitTargets = [];
    const lanternPositions = [];

    for (const d of drawables) {
      if (d.type === 'bridge') {
        const br = d.item;
        const packBridge = this._resolveBridgeAsset(br);
        if (packBridge && packBridge.item) {
          const c = isoToWorld(br.centerGx, br.centerGy, -0.05);
          this._drawSprite(
            ctx,
            packBridge.item,
            c.x,
            c.y,
            1.0,
            Boolean(packBridge.flipX),
            br.style === 'stepping_stones' ? 0 : 22,
            pal
          );
        } else if (roman) {
          this._drawRomanBridge(ctx, br, pal);
        } else {
          this._drawProceduralBridge(ctx, br, pal);
        }
      } else if (d.type === 'prop') {
        const p = d.item;
        const c = isoToWorld(p.gx, p.gy, p.elev || 0);
        const asset = this._resolvePropAsset(p);
        if (asset && asset.skip) {
          continue;
        }
        if (asset) {
          this._drawSprite(
            ctx,
            asset,
            c.x,
            c.y,
            p.scale || 1,
            p.flipX,
            p.kind === 'toro_lantern' ? 12 : 18,
            pal
          );
        } else if (p.kind === 'toro_lantern') {
          this._drawProceduralToroLantern(ctx, c.x, c.y, p.scale || 1, pal);
        } else if (p.kind === 'bamboo_fence') {
          if (roman) {
            this._drawRomanLowWall(ctx, c.x, c.y, p.axis || 'x', p.scale || 1, pal);
          } else {
            this._drawProceduralBambooFence(ctx, c.x, c.y, p.axis || 'x', p.scale || 1, pal);
          }
        }
        if (p.isApprovalLantern && p.approvals && p.approvals.length > 0) {
          const apItem = {
            id: p.approvals[0]?.id || p.id,
            kind: 'approval',
            approvalId: p.approvals[0]?.id || '',
            workspaceId: p.pavilionId || '',
            workspace: p.workspaceName || '',
            approvals: p.approvals,
            name: p.workspaceName || 'Approval',
            gx: p.gx,
            gy: p.gy,
          };
          const pulse = this.reducedMotion ? 1 : 0.85 + Math.sin(timeSec * 3.8) * 0.15;
          ctx.save();
          ctx.strokeStyle = `rgba(217, 122, 38, ${(0.72 * pulse).toFixed(2)})`;
          ctx.fillStyle = `rgba(248, 178, 76, ${(0.22 * pulse).toFixed(2)})`;
          ctx.lineWidth = 1.8;
          ctx.beginPath();
          ctx.ellipse(c.x, c.y - 16, 15, 11, 0, 0, Math.PI * 2);
          ctx.fill();
          ctx.stroke();
          ctx.restore();
          this.hitTargets.push({
            x: c.x - 22,
            y: c.y - 48,
            w: 44,
            h: 54,
            item: apItem,
          });
          lanternPositions.push({ x: c.x, y: c.y - 22, r: 84 });
        } else if (p.emitsLight || (roman && p.kind === 'wooden_bench')) {
          lanternPositions.push({ x: c.x + (roman ? 6 : 0), y: c.y - 22, r: 68 });
        }
      } else if (d.type === 'tree') {
        const tr = d.item;
        const c = isoToWorld(tr.gx, tr.gy, tr.elev || 0);
        const asset = this._resolveTreeAsset(tr);
        if (asset) {
          this._drawSprite(ctx, asset, c.x, c.y + 4, tr.scale || 1, tr.flipX, 26 * (tr.scale || 1), pal);
        }
      } else if (d.type === 'pavilion') {
        const pav = d.item;
        const c = isoToWorld(pav.gx, pav.gy, pav.elev || 0);
        const isSelected = this.selectedId === pav.id;
        const isHovered = this.hoveredId === pav.id;

        if (isSelected || isHovered) {
          ctx.save();
          ctx.filter = 'none';
          this._drawIsoDiamond(ctx, c.x, c.y + 4, HALF_W * 2.5, HALF_H * 2.5);
          ctx.fillStyle = isSelected
            ? 'rgba(232, 164, 84, 0.22)'
            : 'rgba(255, 245, 224, 0.16)';
          ctx.strokeStyle = isSelected ? pal.accent : 'rgba(255, 240, 210, 0.65)';
          ctx.lineWidth = isSelected ? 2.2 : 1.4;
          ctx.fill();
          ctx.stroke();
          ctx.restore();
        }

        const asset = this._resolvePavilionAsset(pav);
        const box = this._drawSprite(
          ctx,
          asset,
          c.x,
          c.y + 8,
          pav.scale || 1,
          false,
          (roman ? 52 : 46) * (pav.scale || 1),
          pal
        );
        if (box) {
          this.hitTargets.push({
            x: box.x + box.w * 0.14,
            y: box.y + box.h * 0.18,
            w: box.w * 0.72,
            h: box.h * 0.72,
            item: pav,
          });
        }
        // Subtle warm interior window glow on every pavilion in Golden Hour / Night
        lanternPositions.push({ x: c.x, y: c.y - 26, r: pav.isHero ? 98 : 80 });
      } else if (d.type === 'visitor') {
        const v = d.item;
        const c = isoToWorld(v.gx, v.gy, v.elev || 0);
        const vbox = this._drawVisitor(ctx, v, c.x, c.y, timeSec, pal, lanternPositions);
        this.hitTargets.push({
          x: vbox ? vbox.x - 4 : c.x - 14,
          y: vbox ? vbox.y - 4 : c.y - 36,
          w: vbox ? vbox.w + 8 : 28,
          h: vbox ? vbox.h + 8 : 40,
          item: {
            id: v.id,
            kind: 'conversation',
            name: v.title,
            subtitle: `${v.name} · ${v.state}`,
            summary: v.data.summary || 'Active garden conversation.',
            status: v.state,
            gx: v.gx,
            gy: v.gy,
            data: v.data,
          },
        });
      }
    }

    // Active visitor paths & foot anchors overlay when debug motion grid is active
    if (this.showMotionGrid) {
      this._drawVisitorPathsOverlay(ctx, world);
    }

    // Atmospheric color-grade pass BEFORE warm lantern halos so lanterns glow warmly over twilight!
    ctx.restore(); // exit camera transform

    if (pal.multiplyTint) {
      ctx.save();
      ctx.globalCompositeOperation = 'multiply';
      ctx.fillStyle = pal.multiplyTint;
      ctx.fillRect(0, 0, this.vw, this.vh);
      ctx.restore();
    }
    if (pal.washTint) {
      ctx.save();
      ctx.fillStyle = pal.washTint;
      ctx.fillRect(0, 0, this.vw, this.vh);
      ctx.restore();
    }

    // Re-enter camera transform for luminous lantern halos & drifting petals above the night/golden veil
    ctx.save();
    ctx.translate(this.vw * 0.5, this.vh * 0.5);
    ctx.scale(this.camera.zoom, this.camera.zoom);
    ctx.translate(-this.camera.x, -this.camera.y);

    // -----------------------------------------------------------------------
    // LAYER 3: Warm Lantern Halos & Drifting Petals / Sunlit Pollen
    // -----------------------------------------------------------------------
    if (pal.lanternGlow > 0.12) {
      ctx.save();
      ctx.globalCompositeOperation = 'lighter';
      for (const l of lanternPositions) {
        const flicker = this.reducedMotion ? 1 : 0.94 + Math.sin(timeSec * 3.1 + l.x * 0.05) * 0.06;
        const rad = l.r * flicker * (0.68 + pal.lanternGlow * 0.55);
        const grad = ctx.createRadialGradient(l.x, l.y, 2, l.x, l.y, rad);
        grad.addColorStop(0, `rgba(255, 214, 132, ${0.56 * pal.lanternGlow})`);
        grad.addColorStop(0.42, `rgba(248, 162, 68, ${0.24 * pal.lanternGlow})`);
        grad.addColorStop(1, 'rgba(248, 162, 68, 0)');
        ctx.fillStyle = grad;
        ctx.beginPath();
        ctx.arc(l.x, l.y, rad, 0, Math.PI * 2);
        ctx.fill();
      }
      ctx.restore();
    }

    // Drifting maple/sakura petals (Kyoto) or warm olive-blossom motes (Roman Villa)
    const particleColors = roman ? pal.romanPetalColors : pal.petalColors;
    ctx.save();
    for (const p of this.petals) {
      ctx.save();
      ctx.translate(p.x, p.y);
      ctx.rotate(p.rot);
      ctx.fillStyle = particleColors[p.colorIdx % particleColors.length];
      ctx.globalAlpha = roman
        ? this.atmosphereId === 'night'
          ? 0.45
          : 0.55
        : this.atmosphereId === 'night'
          ? 0.62
          : 0.78;
      const sz = roman ? p.size * 0.76 : p.size;
      ctx.beginPath();
      ctx.ellipse(0, 0, sz, sz * 0.56, 0, 0, Math.PI * 2);
      ctx.fill();
      ctx.restore();
    }
    ctx.restore();

    ctx.restore(); // exit camera transform

    // -----------------------------------------------------------------------
    // LAYER 4: Crisp Screen-Space Pavilion Labels & Approval Badges
    // -----------------------------------------------------------------------
    if (this.showLabels) {
      this._renderLabels(ctx, world, pal);
    }

    if (this.showMotionGrid) {
      this._drawMotionGridLegend(ctx, world);
    }

    ctx.restore();
  }

  _renderLabels(ctx, world, pal) {
    const placedBoxes = [];
    this.labelHitTargets = [];
    const fontFamily = '"Inter", system-ui, -apple-system, sans-serif';
    const isNight = this.atmosphereId === 'night';

    for (const pav of world.pavilions) {
      const anchor = isoToWorld(pav.gx, pav.gy, pav.elev || 0);
      const sp = this.worldToScreen(anchor.x, anchor.y - 134 * (pav.scale || 1));

      // Skip labels far off-screen
      if (sp.x < -80 || sp.x > this.vw + 80 || sp.y < -40 || sp.y > this.vh + 40) continue;

      const isRoom = pav.kind === 'room';
      const isBranched = isRoom && Boolean(pav.data?.branched);
      ctx.font = pav.isHero ? `600 12.5px ${fontFamily}` : `600 11.5px ${fontFamily}`;
      const titleText = pav.name;
      const textW = ctx.measureText(titleText).width;
      const hasApproval = pav.approvals && pav.approvals.length > 0;
      const badgeW = hasApproval ? 20 : isBranched ? 18 : 0;
      const pillW = Math.ceil(textW + 22 + badgeW);
      const pillH = pav.isHero ? 26 : 24;

      let x = Math.round(sp.x - pillW * 0.5);
      let y = Math.round(sp.y - pillH * 0.5);

      // Clamp cleanly inside viewport horizontal bounds so text never clips
      const topSafe = this.vw <= 780 ? 74 : 60;
      const botSafe = this.vw <= 780 ? 116 : 64;
      x = Math.max(10, Math.min(this.vw - pillW - 10, x));
      y = Math.max(topSafe, Math.min(this.vh - pillH - botSafe, y));

      // Simple vertical nudge to avoid overlapping another label
      for (const box of placedBoxes) {
        const overlapX = x < box.x + box.w + 6 && x + pillW + 6 > box.x;
        const overlapY = y < box.y + box.h + 4 && y + pillH + 4 > box.y;
        if (overlapX && overlapY) {
          y = box.y - pillH - 5;
        }
      }
      placedBoxes.push({ x, y, w: pillW, h: pillH });
      this.labelHitTargets.push({ x, y, w: pillW, h: pillH, item: pav });

      const isSelected = this.selectedId === pav.id;

      ctx.save();
      if (isRoom) {
        ctx.fillStyle = isNight ? 'rgba(15, 48, 50, 0.92)' : 'rgba(224, 245, 241, 0.95)';
        ctx.strokeStyle = isSelected
          ? pal.accent
          : isNight
            ? 'rgba(94, 214, 198, 0.78)'
            : 'rgba(24, 128, 118, 0.72)';
      } else {
        ctx.fillStyle = pal.labelBg;
        ctx.strokeStyle = isSelected ? pal.accent : pal.labelBorder;
      }
      ctx.lineWidth = isSelected ? 1.8 : isRoom ? 1.25 : 1;

      const r = 8;
      ctx.beginPath();
      ctx.roundRect(x, y, pillW, pillH, r);
      ctx.fill();
      ctx.stroke();

      // Status dot
      const dotColor = isRoom
        ? isBranched
          ? '#d9822b'
          : isNight
            ? '#5ed6c6'
            : '#16877c'
        : pav.status === 'building'
          ? '#d6822c'
          : pav.status === 'active'
            ? pal.teal
            : '#5c946e';
      ctx.fillStyle = dotColor;
      ctx.beginPath();
      ctx.arc(x + 9, y + pillH * 0.5, 3.4, 0, Math.PI * 2);
      ctx.fill();

      // Label text
      ctx.fillStyle = isRoom ? (isNight ? '#dcfaf5' : '#0f3d38') : pal.labelText;
      ctx.textBaseline = 'middle';
      ctx.fillText(titleText, x + 17, y + pillH * 0.5 + 0.5);

      // Pending approval warm amber seal or branched room heads seal
      if (hasApproval) {
        const bx = x + pillW - 12;
        const by = y + pillH * 0.5;
        ctx.fillStyle = '#d97a26';
        ctx.beginPath();
        ctx.arc(bx, by, 7, 0, Math.PI * 2);
        ctx.fill();
        ctx.fillStyle = '#fff9f0';
        ctx.font = `700 10px ${fontFamily}`;
        ctx.textAlign = 'center';
        ctx.fillText(String(pav.approvals.length), bx, by + 0.5);
        ctx.textAlign = 'left';
        this.labelHitTargets.push({
          x: bx - 11,
          y: by - 11,
          w: 22,
          h: 22,
          item: {
            id: pav.approvals[0]?.id || pav.id,
            kind: 'approval',
            approvalId: pav.approvals[0]?.id || '',
            workspaceId: pav.id,
            workspace: pav.name,
            approvals: pav.approvals,
            name: pav.name,
          },
        });
      } else if (isBranched) {
        const headsCount = Number(pav.data?.headsCount || pav.data?.heads?.length || 2);
        const bx = x + pillW - 11;
        const by = y + pillH * 0.5;
        ctx.fillStyle = isNight ? '#21786e' : '#16877c';
        ctx.beginPath();
        ctx.arc(bx, by, 6.5, 0, Math.PI * 2);
        ctx.fill();
        ctx.fillStyle = '#f2fffd';
        ctx.font = `700 9.5px ${fontFamily}`;
        ctx.textAlign = 'center';
        ctx.fillText(String(headsCount), bx, by + 0.5);
        ctx.textAlign = 'left';
      }

      ctx.restore();
    }
  }
}
