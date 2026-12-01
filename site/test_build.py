"""Tests for site/build.py.

Run: uv run --with pytest --with 'markdown-it-py>=3,<5' --with 'mdit-py-plugins>=0.4,<1' \
         pytest site/test_build.py -q
"""

import importlib.util
import re
from pathlib import Path

import pytest

SITE = Path(__file__).resolve().parent
PAGES = ["whitepaper.html", "yellow-paper.html", "start-here.html"]


def _load():
    spec = importlib.util.spec_from_file_location("site_build", SITE / "build.py")
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


@pytest.fixture(scope="module")
def built(tmp_path_factory):
    out = tmp_path_factory.mktemp("site")
    assert _load().main(["--out", str(out)]) == 0
    return out


def read(built, name):
    return (built / name).read_text(encoding="utf-8")


@pytest.mark.parametrize("name", PAGES)
def test_page_exists(built, name):
    assert (built / name).is_file()


@pytest.mark.parametrize("name", PAGES)
def test_title_nav_and_source_link(built, name):
    page = read(built, name)
    m = re.search(r"<title>(.+?)</title>", page)
    assert m and m.group(1).strip()
    assert 'aria-label="Site pages"' in page
    for target in ("index.html", "whitepaper.html", "yellow-paper.html", "start-here.html"):
        assert f'href="{target}"' in page
    assert re.search(
        r'<a href="https://github\.com/[^"]+/blob/master/docs/[^"]+\.md">Source on GitHub</a>', page
    )
    assert 'class="toc"' in page


@pytest.mark.parametrize("name", PAGES)
def test_no_external_requests(built, name):
    page = read(built, name)
    assert not re.search(r'\bsrc="(?:https?:)?//', page)
    assert not re.search(r'<link[^>]+href="(?:https?:)?//', page)
    assert "@import" not in page and "url(http" not in page
    css = (built / "assets" / "site.css").read_text(encoding="utf-8")
    assert "http://" not in css and "https://" not in css and "@import" not in css


@pytest.mark.parametrize("name", PAGES)
def test_template_adds_no_em_dash(built, name):
    page = read(built, name)
    shell = re.sub(r"<article>.*?</article>", "", page, flags=re.S)
    assert "—" not in shell
    assert "—" not in (built / "assets" / "site.css").read_text(encoding="utf-8")


def test_links_between_papers_become_site_links(built):
    page = read(built, "whitepaper.html")
    assert "docs/spec/yellow-paper.md" not in page
    assert 'href="yellow-paper.html"' in page
    assert "https://github.com/levitatingflyfisher/openDaisugi/blob/master/VISION.md" in page


def test_build_is_deterministic(built, tmp_path):
    _load().main(["--out", str(tmp_path)])
    for name in PAGES:
        assert read(built, name) == read(tmp_path, name)


def test_every_asset_link_carries_the_hash_of_its_file(built):
    """A phone paired the new page with a cached old site.css and
    the chevrons broke. Every link into assets/ in the built site names the
    file's content hash, so a changed file is a new address."""
    import hashlib

    def h(path):
        return hashlib.sha256(path.read_bytes()).hexdigest()[:10]

    pages = sorted(built.glob("*.html"))
    assert len(pages) == 4
    seen = set()
    for page_path in pages:
        text = page_path.read_text(encoding="utf-8")
        assert re.search(r'href="assets/site\.css\?v=[0-9a-f]{10}"', text), page_path.name
        assert not re.search(r'="assets/[^"?]+"', text), page_path.name
        for rel, v in re.findall(r'="(assets/[^"?]+)\?v=([^"]+)"', text):
            assert v == h(built / rel), (page_path.name, rel)
            seen.add(rel)
    assert {"assets/site.css", "assets/sim-delivery.webp"} <= seen
    css = (built / "assets" / "site.css").read_text(encoding="utf-8")
    fonts = re.findall(r"url\((fonts/[^)?]+)\?v=([0-9a-f]{10})\)", css)
    assert len(fonts) == 4 and "url(fonts/" not in re.sub(
        r"url\(fonts/[^)]+\?v=[0-9a-f]{10}\)", "", css
    )
    for rel, v in fonts:
        assert v == h(built / "assets" / rel)
    # the source keeps plain links, so a local preview needs no build
    assert 'href="assets/site.css"' in (SITE / "index.html").read_text(encoding="utf-8")


def test_every_file_in_assets_is_shown_by_a_page(built):
    """A picture the page stopped showing stayed in assets/ and was still served.
    Each file in site/assets is linked from a built page or from site.css. The font
    licences are the one exception: they ship beside the fonts they cover."""
    linked = set()
    for page_path in built.glob("*.html"):
        linked |= set(re.findall(r'="(assets/[^"?]+)\?v=', page_path.read_text(encoding="utf-8")))
    css = (built / "assets" / "site.css").read_text(encoding="utf-8")
    linked |= {"assets/" + rel for rel in re.findall(r"url\((fonts/[^)?]+)\?v=", css)}
    on_disk = {
        "assets/" + p.relative_to(SITE / "assets").as_posix()
        for p in (SITE / "assets").rglob("*")
        if p.is_file() and not re.fullmatch(r"OFL-[A-Za-z]+\.txt", p.name)
    }
    assert sorted(on_disk - linked) == []


def test_on_a_phone_the_chevron_labels_stay_clear_of_the_slanted_cut():
    """At 360 px "Code and a" ran into the 12 px cut at the step's
    point. On phones the middle steps keep at least 12 px inside each slant
    (checked in Chrome and Firefox at 360 and 390 px)."""
    css = (SITE / "assets" / "site.css").read_text(encoding="utf-8")
    phone = re.search(r"@media \(max-width:30rem\)\{(.*?\})\}", css).group(1)
    pad = re.search(r"\.sp-steps li\{padding:\S+ (\d+)px \S+ (\d+)px\}", phone)
    assert pad and int(pad[1]) >= 12 and int(pad[2]) >= 12, phone


def _loop_count(path):
    """The loop count of an animated WebP, or None for a still one."""
    b = path.read_bytes()
    i = b.find(b"ANIM")
    return None if i < 0 else int.from_bytes(b[i + 12 : i + 14], "little")


def test_moving_pictures_play_once_and_hold():
    """A reader can always read the final state: nothing on the page loops."""
    moving = [p for p in sorted((SITE / "assets").glob("*.webp")) if _loop_count(p) is not None]
    assert moving
    for p in moving:
        assert _loop_count(p) == 1, p.name
    css = (SITE / "assets" / "site.css").read_text(encoding="utf-8")
    assert "infinite" not in css
    assert not re.search(r"@keyframes [fg]\d+\{[^@]*100%\{opacity:0", css)


def _play_ms(path):
    """How long an animated WebP plays, from its frames."""
    b = path.read_bytes()
    i, ms = 12, 0
    while i < len(b):
        size = int.from_bytes(b[i + 4 : i + 8], "little")
        if b[i : i + 4] == b"ANMF":
            ms += int.from_bytes(b[i + 20 : i + 23], "little")
        i += 8 + size + (size & 1)
    return ms


def test_each_robot_picture_starts_as_a_drawing_and_loads_its_simulation_late():
    """The line drawing is in the markup. The simulation has no src until the script plays it."""
    index = (SITE / "index.html").read_text(encoding="utf-8")
    figs = re.findall(
        r'<figure id="fig-([a-z]+)" class="wide cycle" data-sim="assets/([^"]+)" data-ms="(\d+)">([\s\S]*?)</figure>',
        index,
    )
    assert [f[0] for f in figs] == ["delivery", "patrol", "many"]
    for name, sim, ms, body in figs:
        assert f'<svg id="dg-{name}" class="dg scene"' in body
        img = re.search(r"<img[^>]*>", body).group(0)
        assert " src=" not in img and 'alt="' in img
        assert _play_ms(SITE / "assets" / sim) == int(ms)
        assert f'href="assets/{sim}"' in body
    assert "<picture" not in index


def test_no_machine_details_on_the_public_pages():
    """No build timing, core count or memory size of anyone's machine."""
    for rel in ("site/index.html", "site/start-here.html", "site/CLAIMS.md", "docs/start-here.md"):
        text = (SITE.parent / rel).read_text(encoding="utf-8")
        assert not re.search(r"\b\d+[- ]?(?:cores?|threads)\b", text, re.I), rel
        assert not re.search(r"\b\d+ ?min(?:utes)? on\b", text, re.I), rel


def test_the_main_page_has_no_open_block():
    index = (SITE / "index.html").read_text(encoding="utf-8")
    assert "<h3>Open</h3>" not in index
    assert "still to build" not in index.lower()
    assert ">Roadmap</a>" in index


def test_every_section_closes_its_figures():
    index = (SITE / "index.html").read_text(encoding="utf-8")
    sections = re.findall(r'<section id="([^"]+)"([\s\S]*?)</section>', index)
    assert len(sections) >= 8
    for name, body in sections:
        assert body.count("<figure") == body.count("</figure>"), name


def test_each_tile_opens_a_picture_that_exists():
    """Six interactive tabs, each a link to a section and a pointer to that section's picture."""
    index = (SITE / "index.html").read_text(encoding="utf-8")
    tiles = re.findall(
        r'<a class="tile[^"]*" href="#([^"]+)"(?: data-zoom="([^"]+)")?[^>]*>',
        index,
    )
    assert len(tiles) == 6
    assert [s for s, _ in tiles] == ["check", "robots", "actions", "repeats", "sawtooth", "parts"]
    for section, fig in tiles:
        assert f'<section id="{section}"' in index, section
        if fig:
            assert f'<figure id="{fig}"' in index, fig
    # the robots tile plays its delivery sim inline and links to all three scenes below
    assert dict(tiles)["robots"] == ""
    assert dict(tiles)["sawtooth"] == "fig-sawtooth"
    # Sawtooth appears exactly once, right inside the top showcase before #check
    assert index.count('id="sawtooth"') == 1
    assert index.count('id="pando-sawtooth-root"') == 1
    assert (
        index.index('<div class="map"')
        < index.index('<section id="sawtooth"')
        < index.index('<section id="check"')
    )
    for ref in re.findall(r'<use href="#(dg-[^"]+)"', index):
        assert index.count(f'id="{ref}"') == 1, ref


def test_the_main_page_stays_short():
    """The page was 4,252 visible words before the rework. It stays under half."""
    import html as _html

    index = (SITE / "index.html").read_text(encoding="utf-8")
    body = re.sub(r"<(script|style|svg)[\s\S]*?</\1>", "", index)
    words = len(_html.unescape(re.sub(r"<[^>]+>", " ", body)).split())
    assert words < 2000, words


def test_no_render_sits_among_the_small_drawings():
    """The owner: a rendered picture among the line drawings breaks the page.

    The grid holds drawings only. A render shows only inside a robot
    picture that starts as a drawing.
    """
    index = (SITE / "index.html").read_text(encoding="utf-8")
    grid = re.search(r'<div class="map"[\s\S]*?</div>\n', index).group(0)
    assert "<img" not in grid and "<picture" not in grid
    assert grid.count('<svg class="thumb dg"') == 6
    for fig in re.findall(r"<figure[^>]*>[\s\S]*?</figure>", index):
        if "<img" in fig:
            assert re.match(r'<figure id="fig-[a-z]+" class="wide cycle"', fig), fig[:80]


HEADLINE = "Runtime assurance for agents and robots."
DREAM = "In the background, if you turn it on, it dreams: it goes over past work and turns what repeats into muscle memory."


BEATS = (
    "Every action validated before execution.",
    "Repeated work becomes muscle memory, plain code without any model calls.",
)


def _first_screen(index):
    a = index.index('<div class="col hero">')
    return index[a : index.index('<div class="col hero-end">', a)]


def test_the_first_screen():
    """replaces 0198 and 0207: the headline, the owner's two beats
    with muscle memory word for word, a full-width band with the one-line
    install and Get started, then four columns: Built for token efficiency,
    Built for runtime safety, the parts you can swap, and Built for live
    collaboration (PandoR2 + Willow). A phone stacks them in that order so
    the growing tree and chevrons sit above the fold. No measurement is a
    subject: no mark, no legend and no figure in the first screen."""
    index = (SITE / "index.html").read_text(encoding="utf-8")
    first = _first_screen(index)
    head = f'<div class="col hero">\n  <h1>{HEADLINE}</h1>\n'
    head += "".join(f'  <p class="beat">{b}</p>\n' for b in BEATS)
    assert first.startswith(head)
    assert '<p class="gap">' not in first
    band = re.search(r'<div class="band"[\s\S]*?\n</div>', first).group(0)
    one = re.search(r'<pre class="oneline"><code>([^<]*)</code></pre>', band).group(1)
    assert one.startswith("git clone https://github.com/levitatingflyfisher/openDaisugi.git")
    assert one.endswith("scripts/install.sh") and "\n" not in one
    assert '<a class="btn" href="start-here.html">Get started</a>' in band
    assert first.index('<div class="band"') < first.index('<div class="halves">')
    halves = re.findall(r'<section class="half" id="(\w+)"', first)
    assert halves == ["saves", "safe", "swap", "collab"]
    kickers = re.findall(r'<p class="kicker sc">([^<]*)</p>', first)
    assert kickers[1:5] == [
        "Built for token efficiency",
        "Built for runtime safety",
        "Built for modularity",
        "Built for live collaboration",
    ]
    assert "Safe" not in kickers and "Built to save tokens" not in kickers
    collab = re.search(r'<section class="half" id="collab"[\s\S]*?</section>', first).group(0)
    assert '<use href="#dg-collab"/>' in collab
    for credit in ("Victor Taelin", "Grok Projects", "Willow Protocol", "Martin Kleppmann", "Zed"):
        assert credit in collab, credit
    assert "PandoR2 Memory" in collab and "Willow Multiplayer" in collab
    swap = re.search(r'<section class="half" id="swap"[\s\S]*?</section>', first).group(0)
    assert re.findall(r"<li><b>([^<]+)</b>", swap) == [
        "Agent multiplexer &amp; rooms",
        "Harness",
        "Safety &amp; repeats",
        "Memory",
        "Router",
        "Model",
    ]
    # Each part shows clean editorial module badges, then Compatible with: peer tools.
    assert re.findall(r'<span class="mod-badge">([^<]+)</span>', swap) == [
        "Coppice Console",
        "Willow Multiplayer",
        "Sprig Harness",
        "Warden Verifier",
        "Gardener Script Compiler",
        "PandoR2 Memory",
        "Daisugi Router",
    ]
    assert swap.count("<span>Compatible with: ") == 5 and "Ours" not in swap and "Yours" not in swap
    assert "<span>Local: " in swap and "<span>Hosted: " in swap
    for left_out in ("Qwen", "DeepSeek", "Kimi", "GLM", "MiniMax", "Windscribe"):
        assert left_out not in swap, left_out
    words = re.sub(r"<(svg|figure|pre)[\s\S]*?</\1>", "", first)
    text = re.sub(r"<[^>]+>", " ", words)
    for gone in ("Measured", "measured", "legend", "3 times", "GAP", "SWAP", "BANDNOTE"):
        assert gone not in words, gone
    robot = "Of 600 plans, it refused 587, and none of the 13 it accepted enters a forbidden zone."
    assert robot in text, "the one figure allowed: the simulation's plan counts"
    assert not re.search(
        r"\d", text.replace("Z3", "").replace("Mem0", "").replace("PandoR2", "").replace(robot, "")
    ), "no other figure"
    assert text.index("The envelope") < text.index("Warden Verifier")
    assert "simulation only" in text
    assert (
        index[index.index("<main>") :].lower().count("runtime assurance for agents and robots.")
        == 1
    )
    assert re.search(r"<title>[^<]*runtime assurance for agents and robots</title>", index)
    top_nav = re.search(r'<header class="top">[\s\S]*?<nav[^>]*>([\s\S]*?)</nav>', index).group(1)
    for target in ("index.html", "whitepaper.html", "yellow-paper.html", "start-here.html", "#try"):
        assert f'href="{target}"' in top_nav, f"homepage top nav missing {target}"
    for stale in ("#check", "#repeats", "#parts"):
        assert f'href="{stale}"' not in top_nav, f"homepage top nav mixes section anchor {stale}"
    start_here = (SITE.parent / "docs" / "start-here.md").read_text(encoding="utf-8")
    assert "What we have measured" not in start_here
    assert "## The Rust build" in start_here and "DAISUGI_PORT=rust" not in start_here
    assert len(start_here.split()) < 650, len(start_here.split())
    css = (SITE / "assets" / "site.css").read_text(encoding="utf-8")
    assert (
        ".halves{" in css and "repeat(4,minmax(0,1fr))" in css and "repeat(2,minmax(0,1fr))" in css
    )
    assert ".hero .beat{max-width:none}" in css, "desktop hero beat must not orphan-wrap"
    kicker_sz = float(re.search(r"\.half \.kicker\{font-size:([\d.]+)rem", css).group(1))
    h2_sz = float(re.search(r"\.half h2\{font-size:([\d.]+)rem", css).group(1))
    assert kicker_sz > h2_sz, (
        f"column kicker ({kicker_sz}rem) must lead larger than h2 ({h2_sz}rem)"
    )
    assert ".half h2{font-size:1.02rem;line-height:1.34;min-height:2.8em" in css, (
        "desktop columns align visual tops"
    )


def test_the_six_pictures_follow_the_first_screen():
    """The owner asked where the six panels went. They stay: the
    grid of six pictures comes right after the first screen."""
    index = (SITE / "index.html").read_text(encoding="utf-8")
    end = index.index('<div class="col hero-end">')
    grid = index.index('<div class="map"')
    assert end < grid < index.index('<section id="check"')
    assert index[grid:].count('<a class="tile"', 0, index[grid:].index("</div>")) == 6


def hero_meta(index):
    return re.search(r"<dt>What</dt><dd>([^<]*)</dd>", index).group(1)


def test_the_first_screen_shows_the_spectrum_from_full_model_to_checked_code():
    """The owner (0198): the chevrons and plants are the first
    picture, at the top of Built for token efficiency. No figure appears, because
    the repo holds no measured saving to cite."""
    index = (SITE / "index.html").read_text(encoding="utf-8")
    first = _first_screen(index)
    saves = re.search(r'<section class="half" id="saves"[\s\S]*?</section>', first).group(0)
    fig = re.search(r'<figure class="spectrum"[\s\S]*?</figure>', saves).group(0)
    assert first.index('<figure class="spectrum"') < first.index('<svg class="dg"')
    assert re.findall(r"<li>(.*?)</li>", fig) == [
        "Large model",
        "Cheap model",
        "Local model",
        "Code and a few model calls",
        "Plain code",
    ]
    assert re.findall(r"<span>(.*?)</span>", fig) == ["Full model call", "No model call"]
    words = re.search(r"<figcaption>(.*?)</figcaption>", fig).group(1)
    for said in ("fewer model calls", "lower cost", "faster"):
        assert said in words
    assert not re.search(r"\d", re.sub(r"<[^>]+>", "", re.sub(r"<svg[\s\S]*?</svg>", "", fig)))
    css = (SITE / "assets" / "site.css").read_text(encoding="utf-8")
    assert ".sp-steps" in css


def test_the_robot_scenes_stay_at_their_drawn_size_on_desktop():
    """The robot pictures were far too big on desktop."""
    css = (SITE / "assets" / "site.css").read_text(encoding="utf-8")
    assert ".col>figure.cycle,.col>figure.wide.cycle{max-width:30rem}" in css
    assert css.rindex(".col>figure.cycle") > css.rindex(".col>figure.wide{max-width")


def test_the_page_says_plain_code_and_never_deterministic():
    """The right end of the bar is plain code."""
    index = (SITE / "index.html").read_text(encoding="utf-8").lower()
    assert "checked code" not in index and "checked script" not in index
    assert "deterministic" not in index
    assert "plain code" in index


def test_the_bar_is_chevrons_with_a_plant_over_each_step_growing_to_a_full_tree():
    """Replaces the old shoots: one line drawing over each
    chevron, small plant to big plant, ending in a full-grown tree
    with a broad leafy crown, drawn with the same leaf as the others. One stroke
    weight, no fill. Each plant grows once from its base (a dash draw-on breaks
    up under non-scaling strokes in Chromium) and stands still under
    prefers-reduced-motion."""
    index = (SITE / "index.html").read_text(encoding="utf-8")
    svg = re.search(r'<svg class="sp-plants"[\s\S]*?</svg>', _first_screen(index)).group(0)
    assert 'viewBox="0 0 500 100"' in svg and "preserveAspectRatio" not in svg
    assert 'aria-hidden="true"' in svg and "<image" not in svg and "fill=" not in svg
    plants = re.findall(r"<g>([\s\S]*?)</g>", svg)
    assert len(plants) == 5, len(plants)
    heights, centres = [], []
    for g in plants:
        nums = [
            float(n)
            for n in re.findall(r"-?\d+(?:\.\d+)?", " ".join(re.findall(r' d="([^"]+)"', g)))
        ]
        xs, ys = nums[0::2], nums[1::2]
        heights.append(max(ys) - min(ys))
        centres.append((min(xs) + max(xs)) / 2)
    assert heights == sorted(heights) and len(set(heights)) == 5, heights
    assert all(abs(c - x) < 15 for c, x in zip(centres, (50, 150, 250, 350, 450), strict=True)), (
        centres
    )

    # the full tree: the widest plant, with by far the most leaves (closed
    # outlines that end where they start), in the crown above the trunk
    def leaves(g):
        return [
            d
            for d in re.findall(r' d="([^"]+)"', g)
            if d.count(" C") == 2
            and d.split()[0][1:] + " " + d.split()[1] == " ".join(d.split()[-2:])
        ]

    counts = [len(leaves(g)) for g in plants]
    widths = []
    for g in plants:
        xs = [
            float(n)
            for n in re.findall(r"-?\d+(?:\.\d+)?", " ".join(re.findall(r' d="([^"]+)"', g)))
        ][0::2]
        widths.append(max(xs) - min(xs))
    assert counts[4] >= 30 and counts[4] > 2 * max(counts[:4]), counts
    assert widths[4] == max(widths), widths
    css = (SITE / "assets" / "site.css").read_text(encoding="utf-8")
    assert "clip-path:polygon(" in css.replace(" ", "")
    assert "sp-shoots" not in css and "sp-shoots" not in index
    assert re.search(
        r"\.sp-plants path\{fill:none;stroke:var\(--cedar\);stroke-width:1\.6px;[^}]*vector-effect:non-scaling-stroke",
        css,
    )
    assert (
        "@keyframes sp-grow" in css
        and "stroke-dasharray" not in css[css.index(".sp-plants") :][:600]
    )
    reduced = re.search(r"@media \(prefers-reduced-motion: ?reduce\)\{[^@]*\.sp-plants[^}]*\}", css)
    assert reduced, "the plants must stand still under prefers-reduced-motion"


def test_the_clickable_pictures_say_what_they_are():
    index = (SITE / "index.html").read_text(encoding="utf-8")
    grid = index[index.index('<div class="map"') : index.index('<section id="sawtooth"')]
    assert grid.index(
        '<p class="map-hint">Six pictures of how it works. Select any tab to inspect it below.</p>'
    ) < grid.index('class="tile')
    tags = re.findall(r'<span class="scent-tag">([^<]+)</span>', grid)
    assert (
        len(tags) == 6
        and tags.count("See diagram") == 4
        and tags.count("Watch sims") == 1
        and tags.count("Interactive chart") == 1
    ), tags


def test_the_dreaming_idea_is_in_how_repeats_work_and_the_analogies_stay_in_the_white_paper():
    """The page says what the code does: the tend runs in the
    background once the user has said yes, and it does not wait for idle."""
    index = (SITE / "index.html").read_text(encoding="utf-8")
    repeats = re.search(r'<section id="repeats"[\s\S]*?</section>', index).group(0)
    assert f"<p>{DREAM}</p>" in repeats
    assert index.count(DREAM) == 1
    for word in ("RANSAC", "vector store", "vector-store"):
        assert word not in index


def test_the_arrows_drawing_reads_when_its_animation_never_starts():
    """The markup shows the final picture. The animation is an addition the script starts."""
    css = (SITE / "assets" / "site.css").read_text(encoding="utf-8")
    rules = re.findall(r"([^{}]+)\{([^{}]*animation:[^{}]*)\}", css)
    moving = [sel.strip() for sel, body in rules if "animation:none" not in body]
    assert moving and all(r.startswith((".anim.go ", ".sp-plants.go ")) for r in moving), moving
    index = (SITE / "index.html").read_text(encoding="utf-8")
    svg = re.search(r'<svg id="dg-anim" class="([^"]+)"', index).group(1)
    assert "go" not in svg.split()
    assert "classList.add('go')" in index


def test_no_pair_of_clipped_sentences_set_against_each_other():
    """House rule: no "X does this. Y does that." Each statement is one plain sentence.

    Two neighbouring sentences of five words or fewer are that shape.
    """
    import html as _html

    index = (SITE / "index.html").read_text(encoding="utf-8")
    body = re.sub(r"<(script|style|svg|pre)[\s\S]*?</\1>", " ", index)
    found = []
    # \\b keeps <p from matching <picture and <li from matching <link
    for _tag, block in re.findall(r"<(p|h2|h3|li|figcaption|dd)\b[^>]*>([\s\S]*?)</\1>", body):
        text = _html.unescape(re.sub(r"<[^>]+>", "", block)).strip()
        sents = [x for x in re.split(r"(?<=[.])\s+", text) if x]
        for a, b in zip(sents, sents[1:], strict=False):
            if len(a.split()) <= 5 and len(b.split()) <= 5:
                found.append(f"{a} {b}")
    assert not found, found


def test_below_the_first_screen_desktop_is_a_grid():
    """Two columns by default (sections side by side, or text beside
    its drawing), three only for lists of equals (robot scenes, questions). The
    grid starts at 64rem, so a phone keeps one column."""
    index = (SITE / "index.html").read_text(encoding="utf-8")
    pairs = re.findall(
        r'<div class="pairs">\s*<section id="(\w+)"[\s\S]*?<section id="(\w+)"', index
    )
    assert pairs == [("check", "refused"), ("repeats", "flow"), ("parts", "today")]
    robots = re.search(r'<section id="robots"[\s\S]*?</section>', index).group(0)
    assert re.search(r'<div class="g3">\s*<figure id="fig-delivery"', robots)
    questions = re.search(r'<section id="questions"[\s\S]*?</section>', index).group(0)
    assert questions.count('<div class="qa">') == 5 and '<div class="g3 qas">' in questions
    css = (SITE / "assets" / "site.css").read_text(encoding="utf-8")
    grid = css[css.index("Below the first screen") :]
    assert "@media (min-width:64rem)" in grid
    assert ".g2{display:grid;grid-template-columns:repeat(2," in grid
    assert ".g3{display:grid;grid-template-columns:repeat(3," in grid


def test_the_memory_is_pandor2_on_every_page(built):
    """The owner's call: on the site the name is "PandoR2", one word, never
    "Pando" or "Pando R2". On each page the first mention in prose reads
    "PandoR2 (Reversible Recollections)". Code, commands and links keep their
    own spelling (`daisugi pando`, `mcp__pando__`), and the docs are unchanged."""
    import html as _html

    for name in ("index.html", "start-here.html", "whitepaper.html", "yellow-paper.html"):
        page = read(built, name)
        body = page[page.index("<body") :]
        prose = re.sub(r"<(script|style|svg|pre|code)\b[\s\S]*?</\1>", " ", body)
        prose = _html.unescape(re.sub(r"<[^>]+>", " ", prose))
        prose = re.sub(r"\s+", " ", prose)
        names = re.findall(r"\bPando\w*(?: R2)?", prose)
        assert all(n == "PandoR2" for n in names), (name, names)
        if names:
            first = prose.index("PandoR2")
            assert prose[first:].startswith(
                ("PandoR2 (Reversible Recollections)", "PandoR2 Memory (Reversible Recollections)")
            ), name
            assert prose.count("(Reversible Recollections)") == 1, name
    assert "Pando R2" in (SITE.parent / "docs" / "start-here.md").read_text(encoding="utf-8")


def test_a_picture_beside_a_doc_page_reaches_the_site(built):
    # docs/start-here.md shows assets/garden-loop.png from docs/assets/; the
    # site build failed on it (18 Nov) because only site/assets was copied.
    assert (built / "assets" / "garden-loop.png").is_file()
    assert re.search(
        r'src="assets/garden-loop\.png\?v=[0-9a-f]{10}"', (built / "start-here.html").read_text()
    )


def test_a_page_that_opens_with_a_picture_still_has_a_description(built):
    # docs/start-here.md opens with an image, and its description came out
    # empty: the first paragraph held only the picture.
    m = re.search(
        r'<meta name="description" content="([^"]*)">', (built / "start-here.html").read_text()
    )
    assert m and m.group(1).startswith("openDaisugi sits beside")


def test_zero_daisugi_pick_and_zero_knife_across_site_and_docs(built):
    """Owner directives: kill 'daisugi pick:' everywhere in favor of clean
    editorial module badges, and replace 'knife' with 'spoon' in the
    perception-gap analogy moved below the hero."""
    for name in ("index.html", "start-here.html", "whitepaper.html", "yellow-paper.html"):
        text = read(built, name).lower()
        assert "daisugi pick:" not in text, name
        assert "knife" not in text, name
    for rel in ("VISION.md", "docs/spec/yellow-paper.md", "site/CLAIMS.md"):
        text = (SITE.parent / rel).read_text(encoding="utf-8").lower()
        assert "daisugi pick:" not in text, rel
        assert "knife" not in text, rel
    index = read(built, "index.html")
    actions = re.search(r'<section id="actions"[\s\S]*?</section>', index).group(0)
    gap = re.search(r'<p class="gap">([\s\S]*?)</p>', actions).group(1)
    assert "fork" in gap and "spoon" in gap and "perception gap" in gap


def test_a_tile_tap_brings_its_panel_into_view():
    """On a phone the panel is below the six tiles, so a tap scrolls to it."""
    index = (SITE / "index.html").read_text(encoding="utf-8")
    click = index[index.index("tab.addEventListener('click'") :]
    click = click[: click.index("tab.addEventListener('keydown'")]
    assert "activateTab(tab)" in click and "scrollIntoView" in click
    assert "prefers-reduced-motion" in click


def test_the_sawtooth_caption_says_synthetic_and_whose_price():
    index = (SITE / "index.html").read_text(encoding="utf-8")
    fig = index[index.index('<figure id="fig-sawtooth"') :]
    cap = fig[fig.index("<figcaption>") : fig.index("</figcaption>")]
    assert "Synthetic" in cap and "Gemini 4" in cap
