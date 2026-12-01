/* PandoR2 Sawtooth Interactive Canvas Explainer (zero CDN, zero build step).
 * Data synced directly from bench/pando_sawtooth_results.json via bench/pando_sawtooth_bench.py.
 */
(function () {
  "use strict";

  /* BENCH_DATA_START */
  var DATA = {"turns":60,"events":[[1,"Turn 1: Session begins (12,481 tok linear, 12,822 tok Sprig+PandoR2 with byte-locked prefix)."],[11,"Turn 11: First Stateless Sprig handoff resets active window to 13,961 tok while preserving 83% KV cache hit."],[16,"Turn 16: Stateful+PandoR2 rotates cleanly to binary tree (25,500 tok, 100% recall in <= 4 hops)."],[23,"Turn 23: Auto-Compaction cliffs from 147,054 to 42,025 tok (recall drops to 58%, KV cache busts); Sprig+PandoR2 unfolds verbatim in 4 tree hops."],[28,"Turn 28: Stateful+PandoR2 rotates cleanly to binary tree (20,542 tok, 100% recall in <= 5 hops)."],[40,"Turn 40: Auto-Compaction cliffs from 144,698 to 42,782 tok (recall drops to 33%, KV cache busts); Sprig+PandoR2 unfolds verbatim in 5 tree hops."],[41,"Turn 41: Stateful+PandoR2 rotates cleanly to binary tree (24,094 tok, 100% recall in <= 6 hops)."],[54,"Turn 54: Stateful+PandoR2 rotates cleanly to binary tree (19,931 tok, 100% recall in <= 6 hops)."],[56,"Turn 56: Auto-Compaction cliffs from 146,598 to 47,063 tok (recall drops to 8%, KV cache busts); Sprig+PandoR2 unfolds verbatim in 6 tree hops."],[60,"Turn 60: Normal hits 374,982 tok; Auto-Compaction retains 1/12 needles (8%); Sprig+PandoR2 holds 12/12 (100%) at 159k billed tok."]],"strategies":[{"id":"normal","label":"Normal Conversation (No Compaction)","short":"Normal (linear)","summary":{"min_active_tokens":12481,"peak_active_tokens":374982,"mean_active_tokens":191800,"final_active_tokens":374982,"cumulative_raw_input_tokens":11507985,"cumulative_cached_tokens":11133003,"cumulative_billed_tokens":931632,"avg_kv_cache_hit_pct":96.7,"final_exact_recall_pct":100.0,"final_recalled_needles":12,"total_needles":12,"compactions_or_handoffs":0,"max_expand_hops":0},"rows":[[12481,0,12481,0.0,100.0,0,0.0],[14782,0,15406,45.8,100.0,0,84.4],[22565,0,23928,54.7,100.0,1,65.5],[24757,0,27248,66.8,100.0,1,91.1],[35935,0,39664,67.5,100.0,1,68.9],[43163,0,48689,71.9,100.0,2,83.3],[45552,0,53236,77.1,100.0,2,94.8],[52154,0,62116,79.3,100.0,2,87.3],[54582,0,67151,82.2,100.0,2,95.6],[63608,0,78907,82.8,100.0,3,85.8],[71160,0,89639,83.9,100.0,3,89.4],[73433,0,95470,85.7,100.0,3,96.9],[84447,0,110156,85.9,100.0,3,87.0],[86753,0,116684,87.3,100.0,4,97.3],[95876,0,130145,87.7,100.0,4,90.5],[105984,0,145046,88.1,100.0,4,90.5],[108468,0,152830,89.1,100.0,5,97.7],[116943,0,166728,89.5,100.0,5,92.8],[119471,0,175103,90.3,100.0,5,97.9],[127196,0,188802,90.6,100.0,5,93.9],[136922,0,204888,90.8,100.0,5,92.9],[139088,0,213900,91.5,100.0,5,98.4],[147054,0,228820,91.7,100.0,5,94.6],[149231,0,238350,92.3,100.0,6,98.5],[160601,0,257181,92.3,100.0,6,92.9],[168396,0,273006,92.6,100.0,6,95.4],[170718,0,283748,93.0,100.0,6,98.6],[177379,0,298945,93.2,100.0,6,96.2],[179722,0,310157,93.6,100.0,7,98.7],[188420,0,327841,93.7,100.0,7,95.4],[195725,0,344567,93.8,100.0,7,96.3],[198029,0,356657,94.1,100.0,7,98.8],[208664,0,377194,94.2,100.0,7,94.9],[210893,0,389856,94.4,100.0,8,98.9],[219708,0,409216,94.5,100.0,8,96.0],[229149,0,429642,94.6,100.0,8,95.9],[231650,0,443600,94.8,100.0,8,98.9],[239767,0,463300,94.9,100.0,8,96.6],[242094,0,477615,95.1,100.0,9,99.0],[249727,0,497353,95.2,100.0,9,96.9],[260188,0,520300,95.2,100.0,9,96.0],[262424,0,535546,95.4,100.0,9,99.1],[271021,0,557264,95.5,100.0,9,96.8],[273426,0,573220,95.6,100.0,10,99.1],[281411,0,594876,95.7,100.0,10,97.2],[289022,0,616558,95.8,100.0,10,97.4],[291413,0,633400,95.9,100.0,10,99.2],[298842,0,655400,96.0,100.0,10,97.5],[301481,0,672981,96.1,100.0,10,99.1],[310918,0,697492,96.1,100.0,11,97.0],[318598,0,720718,96.2,100.0,11,97.6],[320891,0,738941,96.3,100.0,12,99.3],[332012,0,766106,96.3,100.0,12,96.7],[334150,0,784845,96.4,100.0,12,99.4],[343394,0,810796,96.5,100.0,12,97.3],[353543,0,838115,96.5,100.0,12,97.1],[356036,0,858285,96.6,100.0,12,99.3],[364834,0,884885,96.6,100.0,12,97.6],[367152,0,905445,96.7,100.0,12,99.4],[374982,0,931632,96.7,100.0,12,97.9]]},{"id":"autocompact","label":"Auto-Compaction (Lossy Summary, no PandoR2)","short":"Auto-Compaction (lossy)","summary":{"min_active_tokens":12481,"peak_active_tokens":139088,"mean_active_tokens":81316,"final_active_tokens":68502,"cumulative_raw_input_tokens":4878972,"cumulative_cached_tokens":4397868,"cumulative_billed_tokens":777995,"avg_kv_cache_hit_pct":90.1,"final_exact_recall_pct":8.3,"final_recalled_needles":1,"total_needles":12,"compactions_or_handoffs":3,"max_expand_hops":0},"rows":[[12481,0,12481,0.0,100.0,0,0.0],[14782,0,15406,45.8,100.0,0,84.4],[22565,0,23928,54.7,100.0,1,65.5],[24757,0,27248,66.8,100.0,1,91.1],[35935,0,39664,67.5,100.0,1,68.9],[43163,0,48689,71.9,100.0,2,83.3],[45552,0,53236,77.1,100.0,2,94.8],[52154,0,62116,79.3,100.0,2,87.3],[54582,0,67151,82.2,100.0,2,95.6],[63608,0,78907,82.8,100.0,3,85.8],[71160,0,89639,83.9,100.0,3,89.4],[73433,0,95470,85.7,100.0,3,96.9],[84447,0,110156,85.9,100.0,3,87.0],[86753,0,116684,87.3,100.0,4,97.3],[95876,0,130145,87.7,100.0,4,90.5],[105984,0,145046,88.1,100.0,4,90.5],[108468,0,152830,89.1,100.0,5,97.7],[116943,0,166728,89.5,100.0,5,92.8],[119471,0,175103,90.3,100.0,5,97.9],[127196,0,188802,90.6,100.0,5,93.9],[136922,0,204888,90.8,100.0,5,92.9],[139088,0,213900,91.5,100.0,5,98.4],[42025,147054,282310,89.2,58.3,0,0.0],[44202,0,286588,89.4,58.3,1,95.1],[55572,0,300168,89.0,58.3,1,79.5],[63367,0,310742,89.0,58.3,1,87.7],[65689,0,316232,89.3,58.3,1,96.5],[72350,0,326177,89.3,58.3,1,90.8],[74693,0,332138,89.6,58.3,2,96.9],[83391,0,344570,89.6,58.3,2,89.6],[90696,0,356045,89.7,58.3,2,91.9],[93000,0,362884,90.0,58.3,2,97.5],[103635,0,378169,90.0,58.3,2,89.7],[105864,0,385580,90.3,58.3,3,97.9],[114679,0,399688,90.4,58.3,3,92.3],[124120,0,414863,90.5,58.3,3,92.4],[126621,0,423570,90.8,58.3,3,98.0],[134738,0,438018,91.0,58.3,3,94.0],[137065,0,447082,91.3,58.3,4,98.3],[42782,144698,515470,90.1,33.3,1,0.0],[53243,0,528070,89.9,33.3,1,80.4],[55479,0,532968,90.0,33.3,1,96.0],[64076,0,544339,89.9,33.3,1,86.6],[66481,0,549948,90.1,33.3,2,96.4],[74466,0,561257,90.0,33.3,2,89.3],[82077,0,572591,90.1,33.3,2,90.7],[84468,0,579086,90.2,33.3,2,97.2],[91897,0,590739,90.3,33.3,2,91.9],[94536,0,597972,90.4,33.3,2,97.2],[103973,0,612136,90.5,33.3,3,90.9],[111653,0,625015,90.5,33.3,3,93.1],[113946,0,632890,90.7,33.3,4,98.0],[125067,0,649709,90.7,33.3,4,91.1],[127205,0,658100,91.0,33.3,4,98.3],[136449,0,673704,91.0,33.3,4,93.2],[47063,146598,745774,90.1,8.3,1,0.0],[49556,0,750620,90.1,8.3,1,95.0],[58354,0,761896,90.1,8.3,1,84.9],[60672,0,767131,90.2,8.3,1,96.2],[68502,0,777995,90.1,8.3,1,88.6]]},{"id":"stateful_pando","label":"Stateful + PandoR2 Zoom","short":"Stateful + PandoR2","summary":{"min_active_tokens":12489,"peak_active_tokens":95918,"mean_active_tokens":53911,"final_active_tokens":60763,"cumulative_raw_input_tokens":3234661,"cumulative_cached_tokens":2798972,"cumulative_billed_tokens":575638,"avg_kv_cache_hit_pct":86.5,"final_exact_recall_pct":100.0,"final_recalled_needles":12,"total_needles":12,"compactions_or_handoffs":4,"max_expand_hops":6},"rows":[[12489,0,12489,0.0,100.0,0,0.0],[14790,0,15414,45.8,100.0,0,84.4],[22573,0,23937,54.7,100.0,1,65.5],[24765,0,27258,66.8,100.0,1,91.1],[35943,0,39674,67.5,100.0,1,68.9],[43171,0,48699,71.9,100.0,2,83.3],[45560,0,53247,77.1,100.0,2,94.8],[52162,0,62127,79.3,100.0,2,87.3],[54590,0,67163,82.2,100.0,2,95.6],[63616,0,78918,82.8,100.0,3,85.8],[71168,0,89651,83.9,100.0,3,89.4],[73441,0,95482,85.7,100.0,3,96.9],[84455,0,110168,85.9,100.0,3,87.0],[86761,0,116697,87.3,100.0,4,97.3],[95884,0,130158,87.7,100.0,4,90.5],[25500,105992,155658,85.0,100.0,4,0.0],[27984,0,159417,85.2,100.0,5,91.1],[36459,0,169291,84.8,100.0,5,76.8],[38987,0,173642,85.2,100.0,5,93.5],[46712,0,183317,85.1,100.0,5,83.5],[56438,0,195378,85.0,100.0,5,82.8],[58604,0,200366,85.6,100.0,5,96.3],[66570,0,211262,85.7,100.0,5,88.0],[68747,0,216768,86.4,100.0,6,96.8],[80117,0,231575,86.3,100.0,6,85.8],[87912,0,243376,86.6,100.0,6,91.1],[90234,0,250094,87.3,100.0,6,97.4],[20542,96895,270636,86.1,100.0,6,0.0],[22885,0,274006,86.2,100.0,7,89.8],[31583,0,283848,85.9,100.0,7,72.5],[38888,0,292732,85.8,100.0,7,81.2],[41192,0,296981,86.0,100.0,7,94.4],[51827,0,309675,85.8,100.0,7,79.5],[54056,0,314496,86.1,100.0,8,95.9],[62871,0,326013,86.1,100.0,8,86.0],[72312,0,338598,86.1,100.0,8,86.9],[74813,0,344714,86.5,100.0,8,96.7],[82930,0,356572,86.7,100.0,8,90.2],[85257,0,363046,87.1,100.0,9,97.3],[92890,0,374942,87.3,100.0,9,91.8],[24094,103351,399036,86.4,100.0,9,0.0],[26330,0,402476,86.4,100.0,9,91.5],[34927,0,412390,86.2,100.0,9,75.4],[37332,0,416541,86.4,100.0,10,93.6],[45317,0,426393,86.3,100.0,10,82.4],[52928,0,436270,86.3,100.0,10,85.6],[55319,0,441307,86.5,100.0,10,95.7],[62748,0,451502,86.5,100.0,10,88.2],[65387,0,457278,86.8,100.0,10,96.0],[74824,0,469985,86.8,100.0,11,87.4],[82504,0,481406,86.9,100.0,11,90.7],[84797,0,487824,87.2,100.0,12,97.3],[95918,0,503185,87.2,100.0,12,88.4],[19931,98056,523116,86.7,100.0,12,0.0],[29175,0,533356,86.5,100.0,12,68.3],[39324,0,544964,86.3,100.0,12,74.2],[41817,0,549423,86.4,100.0,12,94.0],[50615,0,560312,86.4,100.0,12,82.6],[52933,0,565161,86.5,100.0,12,95.6],[60763,0,575638,86.5,100.0,12,87.1]]},{"id":"stateless_sprig_pando","label":"Stateless Sprig + PandoR2","short":"Stateless Sprig + PandoR2","summary":{"min_active_tokens":12822,"peak_active_tokens":28448,"mean_active_tokens":20325,"final_active_tokens":27575,"cumulative_raw_input_tokens":1219505,"cumulative_cached_tokens":1116419,"cumulative_billed_tokens":158907,"avg_kv_cache_hit_pct":91.5,"final_exact_recall_pct":100.0,"final_recalled_needles":12,"total_needles":12,"compactions_or_handoffs":5,"max_expand_hops":6},"rows":[[12822,0,12822,0.0,100.0,0,0.0],[14102,0,14743,47.6,100.0,0,90.9],[15371,0,16717,63.7,100.0,1,91.7],[16640,0,18755,71.8,100.0,1,92.4],[17923,0,20870,76.7,100.0,1,92.8],[19195,0,23038,80.0,100.0,2,93.4],[20466,0,25269,82.4,100.0,2,93.8],[21740,0,27566,84.3,100.0,2,94.1],[23027,0,29940,85.7,100.0,2,94.4],[24307,0,32371,86.9,100.0,3,94.7],[13961,0,35378,86.6,100.0,3,82.6],[16234,0,38349,86.6,100.0,3,86.0],[17597,0,40524,87.0,100.0,3,92.3],[18948,0,42754,87.4,100.0,4,92.9],[20301,0,45055,87.9,100.0,4,93.3],[21653,0,47422,88.3,100.0,4,93.8],[24137,0,50989,88.4,100.0,5,89.7],[25492,0,53550,88.9,100.0,5,94.7],[26836,0,56169,89.3,100.0,5,95.0],[28184,0,58859,89.7,100.0,5,95.2],[13587,0,61490,89.6,100.0,5,84.9],[14861,0,63443,89.6,100.0,5,91.4],[16134,0,65459,89.7,100.0,5,92.1],[18311,0,68443,89.7,100.0,6,88.1],[19602,0,70649,89.8,100.0,6,93.4],[20880,0,72907,90.0,100.0,6,93.9],[22151,0,75222,90.2,100.0,6,94.3],[23419,0,77598,90.4,100.0,6,94.6],[25762,0,81112,90.4,100.0,7,90.9],[27032,0,83670,90.6,100.0,7,95.3],[13891,0,86604,90.4,100.0,7,83.0],[15163,0,88571,90.5,100.0,7,91.6],[16449,0,90615,90.5,100.0,7,92.2],[17730,0,92719,90.6,100.0,8,92.8],[19002,0,94877,90.6,100.0,8,93.3],[20270,0,97095,90.7,100.0,8,93.7],[21557,0,99396,90.8,100.0,8,94.0],[22828,0,101745,90.9,100.0,8,94.4],[24105,0,104163,91.1,100.0,9,94.7],[25380,0,106643,91.2,100.0,9,95.0],[14350,0,109869,91.0,100.0,9,81.6],[16586,0,112822,90.9,100.0,9,86.5],[17933,0,114998,91.0,100.0,9,92.5],[19281,0,117243,91.0,100.0,10,93.0],[20636,0,119562,91.1,100.0,10,93.4],[21981,0,121939,91.1,100.0,10,93.9],[24372,0,125429,91.1,100.0,10,90.2],[25728,0,128004,91.2,100.0,10,94.7],[27088,0,130650,91.3,100.0,10,95.0],[28448,0,133364,91.4,100.0,11,95.2],[13901,0,136309,91.3,100.0,11,83.0],[15219,0,138322,91.3,100.0,12,91.3],[16539,0,140403,91.3,100.0,12,92.0],[18677,0,143368,91.3,100.0,12,88.6],[19990,0,145615,91.3,100.0,12,93.4],[21308,0,147932,91.3,100.0,12,93.8],[22631,0,150321,91.4,100.0,12,94.2],[23947,0,152768,91.5,100.0,12,94.5],[26265,0,156284,91.5,100.0,12,91.2],[27575,0,158907,91.5,100.0,12,95.2]]}]};
  /* BENCH_DATA_END */

  var SERIES_META = {
    normal: {
      light: "#6e7870",
      dark: "#8e9a91",
      dash: [5, 4],
      width: 1.7,
      recallOffset: -1.4,
      shortMobile: "Normal",
      endLabel: "Normal"
    },
    autocompact: {
      light: "#b83a26",
      dark: "#e06c5b",
      dash: [],
      width: 2.1,
      recallOffset: 0,
      shortMobile: "Auto-Compact",
      endLabel: "Auto-Compact"
    },
    stateful_pando: {
      light: "#8a6a1c",
      dark: "#d9b45a",
      dash: [2, 2],
      width: 1.9,
      recallOffset: -0.7,
      shortMobile: "Stateful+PandoR2",
      endLabel: "Stateful + PandoR2"
    },
    stateless_sprig_pando: {
      light: "#2f5a45",
      dark: "#7fb89a",
      dash: [],
      width: 2.6,
      recallOffset: 0,
      shortMobile: "Sprig+PandoR2",
      endLabel: "Sprig + PandoR2"
    }
  };

  function fmtK(n) {
    if (n >= 1000000) return (n / 1000000).toFixed(2) + "M";
    if (n >= 10000) return Math.round(n / 1000) + "k";
    if (n >= 1000) return (n / 1000).toFixed(1) + "k";
    return String(Math.round(n));
  }

  function fmtExact(n) {
    return Math.round(n).toLocaleString("en-US");
  }

  function clamp(v, lo, hi) {
    return v < lo ? lo : v > hi ? hi : v;
  }

  function getThemePalette() {
    var rootStyle = window.getComputedStyle(document.documentElement);
    var isDark =
      window.matchMedia &&
      window.matchMedia("(prefers-color-scheme: dark)").matches;
    function cssVar(name, fallback) {
      var val = rootStyle.getPropertyValue(name);
      return val && val.trim() ? val.trim() : fallback;
    }
    return {
      isDark: isDark,
      paper: cssVar("--paper", isDark ? "#141a16" : "#f5f6f1"),
      paper2: cssVar("--paper-2", isDark ? "#1a211c" : "#fbfbf8"),
      ink: cssVar("--ink", isDark ? "#e4e8e1" : "#1d2420"),
      muted: cssVar("--muted", isDark ? "#9aa49b" : "#5d665f"),
      line: cssVar("--line", isDark ? "#2c352f" : "#d7dbd2"),
      cedar: cssVar("--cedar", isDark ? "#7fb89a" : "#2f5a45"),
      seal: cssVar("--seal", isDark ? "#d9604f" : "#b83a26"),
      serif: cssVar("--serif", "Georgia, serif"),
      mono: cssVar("--mono", "ui-monospace, monospace"),
      sans: cssVar("--sans", "system-ui, sans-serif")
    };
  }

  function seriesColor(id, isDark) {
    var meta = SERIES_META[id];
    if (!meta) return isDark ? "#e4e8e1" : "#1d2420";
    return isDark ? meta.dark : meta.light;
  }

  function eventForTurn(turn) {
    var best = DATA.events[0];
    for (var i = 0; i < DATA.events.length; i++) {
      if (DATA.events[i][0] <= turn) {
        best = DATA.events[i];
      } else {
        break;
      }
    }
    return best ? best[1] : "";
  }

  function initSawtooth(mount) {
    if (!mount || !DATA || !DATA.strategies) return;
    var reducedMotion =
      window.matchMedia &&
      window.matchMedia("(prefers-reduced-motion: reduce)").matches;

    var state = {
      turnFloat: DATA.turns,
      playing: false,
      hasAutoPlayed: reducedMotion,
      inView: false,
      visible: {
        normal: true,
        autocompact: true,
        stateful_pando: true,
        stateless_sprig_pando: true
      },
      activeId: null,
      scrubbing: false,
      rafId: 0,
      lastTs: 0,
      cssW: 640,
      cssH: 410,
      plotRect: { x0: 50, x1: 600 }
    };

    // Build hairline DOM inside mount (zero box-slop, mobile 390px safe)
    mount.innerHTML = "";

    var controls = document.createElement("div");
    controls.className = "st-controls";

    var playBtn = document.createElement("button");
    playBtn.type = "button";
    playBtn.className = "st-play";
    playBtn.setAttribute("aria-label", "Play or pause 60-turn replay");

    var scrubWrap = document.createElement("label");
    scrubWrap.className = "st-scrub-wrap";
    var scrubLabel = document.createElement("span");
    scrubLabel.className = "st-turn-readout";
    var scrubber = document.createElement("input");
    scrubber.type = "range";
    scrubber.className = "st-scrubber";
    scrubber.min = "1";
    scrubber.max = String(DATA.turns);
    scrubber.step = "1";
    scrubber.value = String(Math.round(state.turnFloat));
    scrubber.setAttribute("aria-label", "Scrub session turn from 1 to 60");
    scrubWrap.appendChild(scrubLabel);
    scrubWrap.appendChild(scrubber);

    controls.appendChild(playBtn);
    controls.appendChild(scrubWrap);

    var toggles = document.createElement("div");
    toggles.className = "st-toggles";
    toggles.setAttribute("role", "group");
    toggles.setAttribute("aria-label", "Toggle context strategies");

    var toggleBtns = {};
    DATA.strategies.forEach(function (s) {
      var btn = document.createElement("button");
      btn.type = "button";
      btn.className = "st-toggle";
      btn.dataset.strategy = s.id;
      btn.setAttribute("aria-pressed", "true");
      var sw = document.createElement("span");
      sw.className = "st-swatch";
      sw.setAttribute("aria-hidden", "true");
      var tx = document.createElement("span");
      tx.className = "st-tlabel";
      tx.textContent = s.short;
      btn.appendChild(sw);
      btn.appendChild(tx);

      btn.addEventListener("click", function () {
        var visibleCount = 0;
        Object.keys(state.visible).forEach(function (k) {
          if (state.visible[k]) visibleCount++;
        });
        if (state.visible[s.id] && visibleCount <= 1) {
          return;
        }
        state.visible[s.id] = !state.visible[s.id];
        btn.setAttribute("aria-pressed", state.visible[s.id] ? "true" : "false");
        btn.classList.toggle("is-off", !state.visible[s.id]);
        updateUI();
        draw();
      });
      btn.addEventListener("pointerenter", function () {
        setHighlight(s.id);
      });
      btn.addEventListener("pointerleave", function () {
        setHighlight(null);
      });
      btn.addEventListener("focus", function () {
        setHighlight(s.id);
      });
      btn.addEventListener("blur", function () {
        setHighlight(null);
      });

      toggleBtns[s.id] = btn;
      toggles.appendChild(btn);
    });

    var canvasWrap = document.createElement("div");
    canvasWrap.className = "st-canvas-wrap";
    var canvas = document.createElement("canvas");
    canvas.className = "st-canvas";
    canvas.tabIndex = 0;
    canvas.setAttribute("role", "application");
    canvas.setAttribute(
      "aria-label",
      "Interactive 60-turn chart of active context window and exact verbatim recall across four strategies. Use left and right arrow keys to scrub turns."
    );
    canvasWrap.appendChild(canvas);

    var callout = document.createElement("p");
    callout.className = "st-callout";
    callout.setAttribute("aria-live", "polite");

    var readoutWrap = document.createElement("div");
    readoutWrap.className = "st-readout-wrap";
    var table = document.createElement("table");
    table.className = "st-table";
    table.innerHTML =
      '<thead><tr>' +
      '<th>Strategy</th>' +
      '<th class="num"><span class="st-wide-only">Active ctx</span><span class="st-narrow-only">Active</span></th>' +
      '<th class="num"><span class="st-wide-only">Exact recall</span><span class="st-narrow-only">Recall</span></th>' +
      '<th class="num"><span class="st-wide-only">Billed (0.05x)</span><span class="st-narrow-only">Billed</span></th>' +
      '<th class="num"><span class="st-wide-only">KV cache</span><span class="st-narrow-only">Cache</span></th>' +
      '</tr></thead>';
    var tbody = document.createElement("tbody");
    var rowEls = {};
    DATA.strategies.forEach(function (s) {
      var tr = document.createElement("tr");
      tr.dataset.strategy = s.id;
      tr.innerHTML =
        '<td><span class="st-dot" aria-hidden="true"></span><span class="st-rname"></span></td>' +
        '<td class="num st-c-active"></td>' +
        '<td class="num st-c-recall"></td>' +
        '<td class="num st-c-billed"></td>' +
        '<td class="num st-c-cache"></td>';
      tr.querySelector(".st-rname").textContent = s.short;
      tr.addEventListener("pointerenter", function () {
        setHighlight(s.id);
      });
      tr.addEventListener("pointerleave", function () {
        setHighlight(null);
      });
      rowEls[s.id] = {
        tr: tr,
        dot: tr.querySelector(".st-dot"),
        rname: tr.querySelector(".st-rname"),
        active: tr.querySelector(".st-c-active"),
        recall: tr.querySelector(".st-c-recall"),
        billed: tr.querySelector(".st-c-billed"),
        cache: tr.querySelector(".st-c-cache")
      };
      tbody.appendChild(tr);
    });
    table.appendChild(tbody);
    readoutWrap.appendChild(table);

    mount.appendChild(controls);
    mount.appendChild(toggles);
    mount.appendChild(canvasWrap);
    mount.appendChild(callout);
    mount.appendChild(readoutWrap);

    var ctx = canvas.getContext("2d");

    function setHighlight(id) {
      if (state.activeId === id) return;
      state.activeId = id;
      DATA.strategies.forEach(function (s) {
        var isMatch = id !== null && s.id === id;
        var isDim = id !== null && s.id !== id;
        toggleBtns[s.id].classList.toggle("is-active", isMatch);
        toggleBtns[s.id].classList.toggle("is-dim", isDim);
        rowEls[s.id].tr.classList.toggle("is-active", isMatch);
        rowEls[s.id].tr.classList.toggle("is-dim", isDim);
      });
      draw();
    }

    function applySwatchColors() {
      var pal = getThemePalette();
      DATA.strategies.forEach(function (s) {
        var col = seriesColor(s.id, pal.isDark);
        var sw = toggleBtns[s.id].querySelector(".st-swatch");
        if (sw) {
          sw.style.borderTopColor = col;
          sw.style.borderTopStyle =
            SERIES_META[s.id].dash.length > 0 ? "dashed" : "solid";
        }
        rowEls[s.id].dot.style.backgroundColor = col;
      });
    }

    function updateUI() {
      var tInt = clamp(Math.round(state.turnFloat), 1, DATA.turns);
      var idx = tInt - 1;
      scrubber.value = String(tInt);
      scrubLabel.textContent = "Turn " + tInt + " / " + DATA.turns;

      if (state.playing) {
        playBtn.textContent = "Pause";
      } else if (tInt >= DATA.turns) {
        playBtn.textContent = "Replay";
      } else {
        playBtn.textContent = "Play";
      }

      callout.textContent = eventForTurn(tInt);
      var autoStrategy = DATA.strategies[1];
      var isCliff = Boolean(autoStrategy && autoStrategy.rows[idx] && autoStrategy.rows[idx][1] > 0);
      callout.classList.toggle("is-cliff", isCliff);

      var isNarrowTable = state.cssW < 520;
      DATA.strategies.forEach(function (s) {
        var r = s.rows[idx];
        var cells = rowEls[s.id];
        var meta = SERIES_META[s.id];
        cells.tr.classList.toggle("is-off", !state.visible[s.id]);
        cells.rname.textContent = isNarrowTable && meta ? meta.shortMobile : s.short;
        cells.active.textContent = isNarrowTable ? fmtK(r[0]) : fmtExact(r[0]);
        cells.recall.textContent = isNarrowTable
          ? Math.round(r[4]) + "%"
          : Math.round(r[4]) + "% (" + r[5] + "/12)";
        cells.billed.textContent = fmtK(r[2]);
        cells.cache.textContent = r[3].toFixed(1) + "%";
        cells.recall.classList.toggle("is-loss", r[4] < 100);
        cells.active.classList.toggle(
          "is-best",
          s.id === "stateless_sprig_pando"
        );
        cells.billed.classList.toggle(
          "is-best",
          s.id === "stateless_sprig_pando"
        );
      });
    }

    function stopLoop() {
      state.playing = false;
      if (state.rafId) {
        cancelAnimationFrame(state.rafId);
        state.rafId = 0;
      }
      updateUI();
    }

    function startLoop(fromStart) {
      if (fromStart || state.turnFloat >= DATA.turns) {
        state.turnFloat = 1;
      }
      state.playing = true;
      state.lastTs = 0;
      updateUI();
      if (!state.rafId) {
        state.rafId = requestAnimationFrame(tick);
      }
    }

    function tick(ts) {
      state.rafId = 0;
      if (!state.playing || !state.inView || document.hidden) {
        return;
      }
      if (!state.lastTs) {
        state.lastTs = ts;
      }
      // Clamp dt to 0.05s so backgrounding never jumps turns
      var dt = Math.min((ts - state.lastTs) / 1000, 0.05);
      state.lastTs = ts;
      // 60 turns over ~9.5 seconds (~6.3 turns/sec)
      state.turnFloat = Math.min(DATA.turns, state.turnFloat + dt * 6.3);
      updateUI();
      draw();
      if (state.turnFloat >= DATA.turns) {
        state.playing = false;
        updateUI();
        draw();
        return;
      }
      state.rafId = requestAnimationFrame(tick);
    }

    function resize() {
      var rect = canvasWrap.getBoundingClientRect();
      if (!rect || rect.width < 10) return;
      var w = Math.max(280, Math.floor(rect.width));
      var h = w < 520 ? 350 : 410;
      var dpr = Math.min(window.devicePixelRatio || 1, 2);
      state.cssW = w;
      state.cssH = h;
      canvas.style.width = w + "px";
      canvas.style.height = h + "px";
      canvas.width = Math.round(w * dpr);
      canvas.height = Math.round(h * dpr);
      applySwatchColors();
      updateUI();
      draw();
    }

    function draw() {
      if (!ctx) return;
      var pal = getThemePalette();
      var dpr = Math.min(window.devicePixelRatio || 1, 2);
      var w = state.cssW;
      var h = state.cssH;
      var narrow = w < 620;

      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      ctx.clearRect(0, 0, w, h);

      // Clean warm paper background
      ctx.fillStyle = pal.paper2;
      ctx.fillRect(0, 0, w, h);

      var padL = narrow ? 44 : 52;
      var padR = narrow ? 16 : 162;
      var padT = 26;
      var padB = 28;
      var gapY = 34;

      var plotW = Math.max(120, w - padL - padR);
      var availH = h - padT - padB - gapY;
      var topH = Math.round(availH * 0.62);
      var botH = availH - topH;

      var topY0 = padT;
      var topY1 = topY0 + topH;
      var botY0 = topY1 + gapY;
      var botY1 = botY0 + botH;

      state.plotRect = { x0: padL, x1: padL + plotW };

      var maxCtx = 400000;
      var curTurn = clamp(state.turnFloat, 1, DATA.turns);
      var curIdx = clamp(Math.floor(curTurn) - 1, 0, DATA.turns - 1);

      function xOfTurn(t) {
        return padL + ((t - 1) / (DATA.turns - 1)) * plotW;
      }
      function yOfCtx(tok) {
        return topY1 - (clamp(tok, 0, maxCtx) / maxCtx) * topH;
      }
      function yOfRecall(pct) {
        return botY1 - (clamp(pct, 0, 100) / 100) * botH;
      }

      // --- Plot Titles ---
      ctx.font = "600 " + (narrow ? "11px " : "12px ") + pal.sans;
      ctx.fillStyle = pal.ink;
      ctx.textAlign = "left";
      ctx.textBaseline = "alphabetic";
      ctx.fillText("Active context window (tokens)", padL, topY0 - 9);
      ctx.fillText("Exact verbatim recall (12 planted needles)", padL, botY0 - 9);

      // --- Top Plot Grid & Y-axis ---
      ctx.font = (narrow ? "10px " : "11px ") + pal.mono;
      ctx.textAlign = "right";
      ctx.textBaseline = "middle";
      var ctxTicks = [0, 100000, 200000, 300000, 400000];
      ctxTicks.forEach(function (val) {
        var y = Math.round(yOfCtx(val)) + 0.5;
        ctx.strokeStyle = val === 0 ? pal.muted : pal.line;
        ctx.lineWidth = val === 0 ? 1 : 0.75;
        ctx.beginPath();
        ctx.moveTo(padL, y);
        ctx.lineTo(padL + plotW, y);
        ctx.stroke();
        ctx.fillStyle = pal.muted;
        ctx.fillText(val === 0 ? "0" : val / 1000 + "k", padL - 7, y);
      });

      // Subtle 140k auto-compaction trigger rule
      var y140 = Math.round(yOfCtx(140000)) + 0.5;
      ctx.save();
      ctx.strokeStyle = pal.seal;
      ctx.globalAlpha = 0.35;
      ctx.setLineDash([3, 4]);
      ctx.lineWidth = 1;
      ctx.beginPath();
      ctx.moveTo(padL, y140);
      ctx.lineTo(padL + plotW, y140);
      ctx.stroke();
      ctx.globalAlpha = 0.75;
      ctx.fillStyle = pal.seal;
      ctx.textAlign = "left";
      ctx.textBaseline = "bottom";
      ctx.font = (narrow ? "9.5px " : "10.5px ") + pal.sans;
      ctx.fillText(narrow ? "140k trigger" : "140k auto-compact trigger", padL + 4, y140 - 3);
      ctx.restore();

      // --- Bottom Plot Grid & Y-axis ---
      ctx.font = (narrow ? "10px " : "11px ") + pal.mono;
      ctx.textAlign = "right";
      ctx.textBaseline = "middle";
      [0, 50, 100].forEach(function (pct) {
        var y = Math.round(yOfRecall(pct)) + 0.5;
        ctx.strokeStyle = pct === 0 ? pal.muted : pal.line;
        ctx.lineWidth = pct === 0 ? 1 : 0.75;
        ctx.beginPath();
        ctx.moveTo(padL, y);
        ctx.lineTo(padL + plotW, y);
        ctx.stroke();
        ctx.fillStyle = pal.muted;
        ctx.fillText(pct + "%", padL - 7, y);
      });

      // --- Shared X-axis Ticks ---
      ctx.font = (narrow ? "10px " : "11px ") + pal.mono;
      ctx.textAlign = "center";
      ctx.textBaseline = "top";
      [1, 10, 20, 30, 40, 50, 60].forEach(function (t) {
        var x = xOfTurn(t);
        ctx.strokeStyle = pal.line;
        ctx.lineWidth = 0.75;
        ctx.beginPath();
        ctx.moveTo(x, botY1);
        ctx.lineTo(x, botY1 + 4);
        ctx.stroke();
        ctx.fillStyle = pal.muted;
        ctx.fillText(t === 1 ? "T1" : String(t), x, botY1 + 7);
      });

      // Helper to build top-plot polyline points up to curTurn (with vertical sawtooth cliffs)
      function buildCtxPoints(strat) {
        var pts = [];
        var maxWhole = clamp(Math.floor(curTurn), 1, DATA.turns);
        for (var i = 0; i < maxWhole; i++) {
          var t = i + 1;
          var r = strat.rows[i];
          var x = xOfTurn(t);
          if (r[1] > 0) {
            pts.push({ x: x, y: yOfCtx(r[1]), cliffPeak: true, turn: t });
          }
          pts.push({ x: x, y: yOfCtx(r[0]), cliffPeak: false, turn: t });
        }
        var frac = curTurn - maxWhole;
        if (frac > 0.001 && maxWhole < DATA.turns) {
          var prevVal = strat.rows[maxWhole - 1][0];
          var nextRow = strat.rows[maxWhole];
          var targetVal = nextRow[1] > 0 ? nextRow[1] : nextRow[0];
          var interp = prevVal + (targetVal - prevVal) * frac;
          pts.push({
            x: xOfTurn(curTurn),
            y: yOfCtx(interp),
            cliffPeak: false,
            turn: curTurn
          });
        }
        return pts;
      }

      // Draw subtle translucent fill under Stateless Sprig + PandoR2 first
      var sprigStrat = DATA.strategies[3];
      if (state.visible.stateless_sprig_pando && sprigStrat) {
        var sprigPts = buildCtxPoints(sprigStrat);
        if (sprigPts.length >= 2) {
          ctx.save();
          ctx.fillStyle = seriesColor("stateless_sprig_pando", pal.isDark);
          ctx.globalAlpha =
            state.activeId && state.activeId !== "stateless_sprig_pando"
              ? 0.04
              : 0.12;
          ctx.beginPath();
          ctx.moveTo(sprigPts[0].x, topY1);
          for (var sp = 0; sp < sprigPts.length; sp++) {
            ctx.lineTo(sprigPts[sp].x, sprigPts[sp].y);
          }
          ctx.lineTo(sprigPts[sprigPts.length - 1].x, topY1);
          ctx.closePath();
          ctx.fill();
          ctx.restore();
        }
      }

      // --- Draw Top Plot Curves ---
      var endLabelsTop = [];
      DATA.strategies.forEach(function (s) {
        if (!state.visible[s.id]) return;
        var meta = SERIES_META[s.id];
        var col = seriesColor(s.id, pal.isDark);
        var dimmed = state.activeId !== null && state.activeId !== s.id;
        var pts = buildCtxPoints(s);
        if (!pts.length) return;

        ctx.save();
        ctx.strokeStyle = col;
        ctx.lineWidth =
          state.activeId === s.id ? meta.width + 0.8 : meta.width;
        ctx.lineJoin = "round";
        ctx.lineCap = "round";
        ctx.globalAlpha = dimmed ? 0.2 : 1;
        ctx.setLineDash(meta.dash);
        ctx.beginPath();
        ctx.moveTo(pts[0].x, pts[0].y);
        for (var k = 1; k < pts.length; k++) {
          ctx.lineTo(pts[k].x, pts[k].y);
        }
        ctx.stroke();
        ctx.setLineDash([]);

        // Cliff markers on Auto-Compaction cache-bust peaks
        if (s.id === "autocompact") {
          for (var c = 0; c < pts.length; c++) {
            if (pts[c].cliffPeak) {
              ctx.beginPath();
              ctx.arc(pts[c].x, pts[c].y, 3.2, 0, Math.PI * 2);
              ctx.fillStyle = pal.paper2;
              ctx.fill();
              ctx.lineWidth = 1.6;
              ctx.strokeStyle = col;
              ctx.stroke();
            }
          }
        }

        // Playhead dot at current tip
        var tip = pts[pts.length - 1];
        ctx.beginPath();
        ctx.arc(tip.x, tip.y, s.id === "stateless_sprig_pando" ? 4 : 3.2, 0, Math.PI * 2);
        ctx.fillStyle = col;
        ctx.fill();
        ctx.restore();

        endLabelsTop.push({
          id: s.id,
          y: tip.y,
          col: col,
          dimmed: dimmed,
          text: meta.endLabel + " " + fmtK(s.rows[curIdx][0])
        });
      });

      // --- Draw Bottom Plot Recall Step Curves ---
      var endLabelsBot = [];
      DATA.strategies.forEach(function (s) {
        if (!state.visible[s.id]) return;
        var meta = SERIES_META[s.id];
        var col = seriesColor(s.id, pal.isDark);
        var dimmed = state.activeId !== null && state.activeId !== s.id;
        var maxWhole = clamp(Math.floor(curTurn), 1, DATA.turns);

        ctx.save();
        ctx.strokeStyle = col;
        ctx.lineWidth =
          state.activeId === s.id ? meta.width + 0.8 : meta.width;
        ctx.globalAlpha = dimmed ? 0.2 : 1;
        ctx.setLineDash(meta.dash);
        ctx.beginPath();

        var firstY = yOfRecall(s.rows[0][4]) + meta.recallOffset;
        ctx.moveTo(xOfTurn(1), firstY);
        var lastY = firstY;

        for (var i = 1; i < maxWhole; i++) {
          var x = xOfTurn(i + 1);
          var y = yOfRecall(s.rows[i][4]) + meta.recallOffset;
          // Crisp step-after transition for honest cliff drop visualization
          ctx.lineTo(x, lastY);
          if (Math.abs(y - lastY) > 0.2) {
            ctx.lineTo(x, y);
          }
          lastY = y;
        }
        var curX = xOfTurn(curTurn);
        ctx.lineTo(curX, lastY);
        ctx.stroke();
        ctx.setLineDash([]);

        // Annotate Auto-Compaction recall drop steps directly on canvas
        if (s.id === "autocompact") {
          ctx.font = "600 " + (narrow ? "9.5px " : "10.5px ") + pal.mono;
          ctx.fillStyle = col;
          ctx.textAlign = "left";
          ctx.textBaseline = "bottom";
          for (var j = 1; j < maxWhole; j++) {
            if (s.rows[j][4] < s.rows[j - 1][4]) {
              var dx = xOfTurn(j + 1);
              var dy = yOfRecall(s.rows[j][4]);
              ctx.beginPath();
              ctx.arc(dx, dy, 3, 0, Math.PI * 2);
              ctx.fill();
              ctx.fillText(Math.round(s.rows[j][4]) + "%", dx + 4, dy - 3);
            }
          }
        }

        // Playhead tip dot
        ctx.beginPath();
        ctx.arc(curX, lastY, s.id === "stateless_sprig_pando" ? 3.8 : 3, 0, Math.PI * 2);
        ctx.fillStyle = col;
        ctx.fill();
        ctx.restore();

        endLabelsBot.push({
          id: s.id,
          y: lastY,
          col: col,
          dimmed: dimmed,
          text:
            s.id === "autocompact"
              ? "Auto-Compact " + Math.round(s.rows[curIdx][4]) + "%"
              : s.id === "stateless_sprig_pando"
                ? "PandoR2 modes 100%"
                : null
        });
      });

      // --- Synchronized Playhead Hairline ---
      var px = Math.round(xOfTurn(curTurn)) + 0.5;
      ctx.save();
      ctx.strokeStyle = pal.ink;
      ctx.globalAlpha = 0.32;
      ctx.lineWidth = 1;
      ctx.setLineDash([2, 3]);
      ctx.beginPath();
      ctx.moveTo(px, topY0);
      ctx.lineTo(px, botY1);
      ctx.stroke();
      ctx.restore();

      // --- Direct End-of-Line Tufte Labels (desktop) ---
      if (!narrow) {
        // Resolve vertical collisions cleanly
        endLabelsTop.sort(function (a, b) {
          return a.y - b.y;
        });
        var minGap = 15;
        for (var a = 1; a < endLabelsTop.length; a++) {
          if (endLabelsTop[a].y - endLabelsTop[a - 1].y < minGap) {
            endLabelsTop[a].y = endLabelsTop[a - 1].y + minGap;
          }
        }
        // Pull back inside top plot bottom if pushed low
        for (var b = endLabelsTop.length - 1; b >= 0; b--) {
          var maxY = topY1 - 4 - (endLabelsTop.length - 1 - b) * minGap;
          if (endLabelsTop[b].y > maxY) endLabelsTop[b].y = maxY;
        }

        ctx.font = "600 11px " + pal.sans;
        ctx.textAlign = "left";
        ctx.textBaseline = "middle";
        endLabelsTop.forEach(function (lab) {
          ctx.save();
          ctx.fillStyle = lab.col;
          ctx.globalAlpha = lab.dimmed ? 0.25 : 1;
          ctx.fillText(lab.text, padL + plotW + 10, lab.y);
          ctx.restore();
        });

        var botFiltered = endLabelsBot.filter(function (l) {
          return l.text !== null;
        });
        botFiltered.sort(function (u, v) {
          return u.y - v.y;
        });
        for (var m = 1; m < botFiltered.length; m++) {
          if (botFiltered[m].y - botFiltered[m - 1].y < minGap) {
            botFiltered[m].y = botFiltered[m - 1].y + minGap;
          }
        }
        botFiltered.forEach(function (lab) {
          ctx.save();
          ctx.fillStyle = lab.col;
          ctx.globalAlpha = lab.dimmed ? 0.25 : 1;
          ctx.fillText(lab.text, padL + plotW + 10, lab.y);
          ctx.restore();
        });
      }
    }

    // --- Pointer Scrubbing directly on Canvas (mouse + touch safe) ---
    function scrubFromClientX(clientX) {
      var rect = canvas.getBoundingClientRect();
      var x = clientX - rect.left;
      var frac = clamp(
        (x - state.plotRect.x0) / Math.max(1, state.plotRect.x1 - state.plotRect.x0),
        0,
        1
      );
      state.turnFloat = 1 + frac * (DATA.turns - 1);
      updateUI();
      draw();
    }

    canvas.addEventListener("pointerdown", function (e) {
      state.hasAutoPlayed = true;
      stopLoop();
      state.scrubbing = true;
      if (canvas.setPointerCapture) {
        try {
          canvas.setPointerCapture(e.pointerId);
        } catch (_err) {}
      }
      scrubFromClientX(e.clientX);
    });
    canvas.addEventListener("pointermove", function (e) {
      if (!state.scrubbing) return;
      scrubFromClientX(e.clientX);
    });
    function endScrub(e) {
      if (!state.scrubbing) return;
      state.scrubbing = false;
      state.turnFloat = Math.round(state.turnFloat);
      if (canvas.releasePointerCapture) {
        try {
          canvas.releasePointerCapture(e.pointerId);
        } catch (_err) {}
      }
      updateUI();
      draw();
    }
    canvas.addEventListener("pointerup", endScrub);
    canvas.addEventListener("pointercancel", endScrub);

    canvas.addEventListener("keydown", function (e) {
      var step = e.shiftKey ? 5 : 1;
      if (e.key === "ArrowLeft") {
        e.preventDefault();
        state.hasAutoPlayed = true;
        stopLoop();
        state.turnFloat = clamp(Math.round(state.turnFloat) - step, 1, DATA.turns);
        updateUI();
        draw();
      } else if (e.key === "ArrowRight") {
        e.preventDefault();
        state.hasAutoPlayed = true;
        stopLoop();
        state.turnFloat = clamp(Math.round(state.turnFloat) + step, 1, DATA.turns);
        updateUI();
        draw();
      } else if (e.key === "Home") {
        e.preventDefault();
        state.hasAutoPlayed = true;
        stopLoop();
        state.turnFloat = 1;
        updateUI();
        draw();
      } else if (e.key === "End") {
        e.preventDefault();
        state.hasAutoPlayed = true;
        stopLoop();
        state.turnFloat = DATA.turns;
        updateUI();
        draw();
      } else if (e.key === " ") {
        e.preventDefault();
        state.hasAutoPlayed = true;
        if (state.playing) stopLoop();
        else startLoop(state.turnFloat >= DATA.turns);
      }
    });

    function onScrub() {
      var nextTurn = clamp(parseInt(scrubber.value, 10) || 1, 1, DATA.turns);
      state.hasAutoPlayed = true;
      stopLoop();
      state.turnFloat = nextTurn;
      updateUI();
      draw();
    }
    scrubber.addEventListener("input", onScrub);
    scrubber.addEventListener("change", onScrub);

    playBtn.addEventListener("click", function () {
      state.hasAutoPlayed = true;
      if (state.playing) {
        stopLoop();
      } else {
        startLoop(state.turnFloat >= DATA.turns);
      }
    });

    // ResizeObserver + color-scheme watcher
    if (window.ResizeObserver) {
      new ResizeObserver(resize).observe(canvasWrap);
    } else {
      window.addEventListener("resize", resize);
    }
    if (window.matchMedia) {
      var mq = window.matchMedia("(prefers-color-scheme: dark)");
      if (mq.addEventListener) {
        mq.addEventListener("change", function () {
          applySwatchColors();
          draw();
        });
      }
    }

    // Pause when scrolled offscreen or tab hidden; play once when scrolled into view
    document.addEventListener("visibilitychange", function () {
      if (document.hidden && state.rafId) {
        cancelAnimationFrame(state.rafId);
        state.rafId = 0;
        state.lastTs = 0;
      } else if (!document.hidden && state.playing && state.inView && !state.rafId) {
        state.lastTs = 0;
        state.rafId = requestAnimationFrame(tick);
      }
    });

    if (window.IntersectionObserver) {
      new IntersectionObserver(
        function (entries) {
          entries.forEach(function (entry) {
            state.inView = entry.isIntersecting;
            if (!state.inView) {
              if (state.rafId) {
                cancelAnimationFrame(state.rafId);
                state.rafId = 0;
                state.lastTs = 0;
              }
            } else {
              if (!state.hasAutoPlayed && !reducedMotion) {
                state.hasAutoPlayed = true;
                startLoop(true);
              } else if (state.playing && !state.rafId) {
                state.lastTs = 0;
                state.rafId = requestAnimationFrame(tick);
              }
            }
          });
        },
        { threshold: 0.1 }
      ).observe(mount);
    } else if (!reducedMotion) {
      state.inView = true;
      state.hasAutoPlayed = true;
      startLoop(true);
    }

    // Tab visibility hooks when embedded in the top showcase
    mount.addEventListener("pando-sawtooth:activate", function () {
      state.inView = true;
      resize();
      if (!state.hasAutoPlayed && !reducedMotion) {
        state.hasAutoPlayed = true;
        startLoop(true);
      } else if (state.playing && !state.rafId) {
        state.lastTs = 0;
        state.rafId = requestAnimationFrame(tick);
      }
    });
    mount.addEventListener("pando-sawtooth:deactivate", function () {
      if (state.rafId) {
        cancelAnimationFrame(state.rafId);
        state.rafId = 0;
        state.lastTs = 0;
      }
    });

    applySwatchColors();
    updateUI();
    resize();
  }

  function boot() {
    var el = document.getElementById("pando-sawtooth-root");
    if (el) initSawtooth(el);
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", boot);
  } else {
    boot();
  }
})();
