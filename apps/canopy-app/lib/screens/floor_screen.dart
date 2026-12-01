import 'dart:math' as math;

import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../models/canopy_models.dart';
import '../state/canopy_controller.dart';
import '../theme/canopy_theme.dart';

/// Floor tab: embeds the live interactive Kyoto Isometric Village on Android
/// (`http://<host>:8096/#token=<token>`) with a crisp custom-painted Kyoto
/// pavilion preview in Sandbox/Desktop/Test, plus uncluttered workspace rows.
class FloorScreen extends StatefulWidget {
  const FloorScreen({super.key, required this.controller});

  final CanopyController controller;

  @override
  State<FloorScreen> createState() => _FloorScreenState();
}

class _FloorScreenState extends State<FloorScreen> {
  final TextEditingController _swarmNoteController = TextEditingController();

  @override
  void dispose() {
    _swarmNoteController.dispose();
    super.dispose();
  }

  static const _auxExact = {
    'docs',
    'doc',
    'notes',
    'private',
    'scratch',
    'tmp',
    'temp',
    'sandbox',
    'worktrees',
    'scripts',
    'inputs',
    'outputs',
    'out',
    'preview',
    'packages',
    'vendor',
    'third_party',
    'archive',
    'backups',
    'backup',
  };

  static const _auxSuffixes = [
    '-notes',
    '_notes',
    '-private',
    '_private',
    '-worktrees',
    '_worktrees',
    '-worktree',
    '_worktree',
    '-out',
    '_out',
    '-services',
    '_services',
    '-box',
    '_box',
    '-preview',
    '_preview',
    '-inputs',
    '_inputs',
    '-docs',
    '_docs',
    '-backup',
    '_backup',
    '-backups',
    '_backups',
    '.github.io',
    '.work',
    'scripts',
  ];

  static bool _isFlagshipRepo(RepoStatus repo) {
    final low = repo.id.trim().toLowerCase();
    if (low.isEmpty || low.startsWith('.')) return false;
    if (_auxExact.contains(low)) return false;
    if (low.startsWith('scratch-') ||
        low.startsWith('scratch_') ||
        low.startsWith('tmp-') ||
        low.startsWith('tmp_')) {
      return false;
    }
    for (final s in _auxSuffixes) {
      if (low.endsWith(s)) return false;
    }
    if (repo.branch == 'untracked' && repo.status == 'unknown') {
      return false;
    }
    return true;
  }

  @override
  Widget build(BuildContext context) {
    final c = widget.controller;
    final colors = context.canopy;
    final state = c.state;
    final swarm = c.swarm;
    final rawRepos = state?.repos ?? const <RepoStatus>[];
    final filteredRepos = rawRepos.where(_isFlagshipRepo).toList();
    final repos = filteredRepos.isNotEmpty ? filteredRepos : rawRepos;
    final useLiveWebView = !kIsWeb &&
        defaultTargetPlatform == TargetPlatform.android &&
        !c.config.sandboxDemoMode &&
        c.health == ConnectionHealth.connected;

    return RefreshIndicator(
      onRefresh: c.refreshAll,
      child: ListView(
        padding: const EdgeInsets.only(bottom: 32),
        children: [
          // Hero Kyoto Isometric Village Viewport
          _VillageHeroStage(
            liveUrl: c.config.floorCanvasUrl,
            useLiveWebView: useLiveWebView,
            repos: repos,
            onOpenFullScreen: c.openIsometricFloor,
          ),
          const Divider(),

          // Flagship Projects (clean hairline rows, zero auxiliary/worktree clutter)
          _SectionHeading(
            title: 'Projects',
            trailing: '${repos.length}',
          ),
          if (repos.isEmpty)
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 4, 16, 16),
              child: Text(
                'No projects loaded.',
                style: TextStyle(color: colors.muted),
              ),
            )
          else
            ...repos.map((repo) => _RepoRow(repo: repo)),
          const Divider(),

          // Swarm
          _SectionHeading(
            title: 'Swarm',
            trailing: '${swarm?.workers.length ?? 0} active',
          ),
          if (swarm != null && swarm.workers.isNotEmpty)
            ...swarm.workers.map((w) => _WorkerRow(worker: w)),
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 8, 16, 16),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                Row(
                  children: [
                    Expanded(
                      child: TextField(
                        key: const Key('swarm-note-field'),
                        controller: _swarmNoteController,
                        decoration: const InputDecoration(
                          hintText: 'Post to #swarm…',
                        ),
                      ),
                    ),
                    const SizedBox(width: 8),
                    FilledButton(
                      key: const Key('swarm-post-btn'),
                      onPressed: () async {
                        final text = _swarmNoteController.text;
                        if (text.trim().isEmpty) return;
                        _swarmNoteController.clear();
                        await c.postSwarmNote(text);
                      },
                      child: const Text('Post'),
                    ),
                  ],
                ),
                const SizedBox(height: 8),
                Align(
                  alignment: Alignment.centerLeft,
                  child: TextButton.icon(
                    key: const Key('trigger-dryrun-swarm-btn'),
                    onPressed: c.launchDryRunSwarm,
                    icon: const Icon(Icons.hub_outlined, size: 18),
                    label: const Text('Dry-run swarm wave'),
                  ),
                ),
              ],
            ),
          ),

          // Compact Pando Memory line
          if (state != null) ...[
            const Divider(),
            _SectionHeading(
              title: 'Pando Memory',
              trailing: '${state.pando.nodes} nodes',
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 0, 16, 16),
              child: Text(
                '${state.pando.store} · ${state.pando.branches.length} branches · ${state.router.activeTier}',
                style: TextStyle(
                  color: colors.muted,
                  fontFamily: 'monospace',
                  fontSize: 13,
                ),
              ),
            ),
          ],
        ],
      ),
    );
  }
}

class _VillageHeroStage extends StatelessWidget {
  const _VillageHeroStage({
    required this.liveUrl,
    required this.useLiveWebView,
    required this.repos,
    required this.onOpenFullScreen,
  });

  final String liveUrl;
  final bool useLiveWebView;
  final List<RepoStatus> repos;
  final VoidCallback onOpenFullScreen;

  @override
  Widget build(BuildContext context) {
    final colors = context.canopy;
    final screenH = MediaQuery.sizeOf(context).height;
    final stageH = (screenH * 0.48).clamp(240.0, 420.0);

    return SizedBox(
      height: stageH,
      width: double.infinity,
      child: Stack(
        fit: StackFit.expand,
        children: [
          if (useLiveWebView)
            AndroidView(
              key: ValueKey('floor-webview-$liveUrl'),
              viewType: 'dev.opendaisugi.canopy/floor_webview',
              creationParams: <String, dynamic>{'url': liveUrl},
              creationParamsCodec: const StandardMessageCodec(),
            )
          else
            CustomPaint(
              painter: _KyotoVillagePainter(
                repos: repos,
                isDark: Theme.of(context).brightness == Brightness.dark,
              ),
            ),
          // Minimal corner label + 1-tap full-screen button (>=48dp)
          Positioned(
            left: 12,
            top: 12,
            child: DecoratedBox(
              decoration: BoxDecoration(
                color: colors.paper.withValues(alpha: 0.88),
                borderRadius: BorderRadius.circular(999),
                border: Border.all(color: colors.hairline),
              ),
              child: Padding(
                padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 7),
                child: Text(
                  'Kyoto Workshop Floor',
                  style: TextStyle(
                    color: colors.ink,
                    fontSize: 12,
                    fontWeight: FontWeight.w700,
                  ),
                ),
              ),
            ),
          ),
          Positioned(
            right: 12,
            bottom: 12,
            child: Material(
              color: colors.accent,
              borderRadius: BorderRadius.circular(999),
              elevation: 2,
              child: InkWell(
                key: const Key('open-isometric-floor-btn'),
                borderRadius: BorderRadius.circular(999),
                onTap: onOpenFullScreen,
                child: ConstrainedBox(
                  constraints: const BoxConstraints(minHeight: 48, minWidth: 48),
                  child: Padding(
                    padding: const EdgeInsets.symmetric(horizontal: 16),
                    child: Row(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        Icon(Icons.open_in_full, size: 17, color: colors.onAccent),
                        const SizedBox(width: 6),
                        Text(
                          'Open Floor',
                          style: TextStyle(
                            color: colors.onAccent,
                            fontSize: 13,
                            fontWeight: FontWeight.w600,
                          ),
                        ),
                      ],
                    ),
                  ),
                ),
              ),
            ),
          ),
        ],
      ),
    );
  }
}

/// Crisp painterly Kyoto Zen Garden diorama for Sandbox/Desktop/Test fallback.
class _KyotoVillagePainter extends CustomPainter {
  const _KyotoVillagePainter({required this.repos, required this.isDark});

  final List<RepoStatus> repos;
  final bool isDark;

  @override
  void paint(Canvas canvas, Size size) {
    final w = size.width;
    final h = size.height;

    // 1. Velvet moss ground gradient
    final bgPaint = Paint()
      ..shader = LinearGradient(
        begin: Alignment.topLeft,
        end: Alignment.bottomRight,
        colors: isDark
            ? const [Color(0xFF1F2F23), Color(0xFF17231A)]
            : const [Color(0xFF6B8A5B), Color(0xFF4F6F47)],
      ).createShader(Rect.fromLTWH(0, 0, w, h));
    canvas.drawRect(Rect.fromLTWH(0, 0, w, h), bgPaint);

    // 2. Turquoise koi canal running SW -> NE
    final canalPath = Path()
      ..moveTo(0, h * 0.78)
      ..lineTo(w * 0.92, h * 0.14)
      ..lineTo(w, h * 0.24)
      ..lineTo(w * 0.08, h * 0.90)
      ..close();
    canvas.drawPath(
      canalPath,
      Paint()..color = isDark ? const Color(0xFF1E5E63) : const Color(0xFF39959A),
    );

    // 3. Stone walkway running NW -> SE (crossing canal with bridge)
    final roadPath = Path()
      ..moveTo(w * 0.06, 0)
      ..lineTo(w * 0.20, 0)
      ..lineTo(w, h * 0.66)
      ..lineTo(w, h * 0.80)
      ..close();
    canvas.drawPath(
      roadPath,
      Paint()..color = isDark ? const Color(0xFF56544D) : const Color(0xFFD5CFC3),
    );

    // 4. Curved stepping flagstones
    final stonePaint = Paint()
      ..color = isDark ? const Color(0xFF6E6A60) : const Color(0xFFE6DFD1);
    for (var i = 0; i < 7; i++) {
      final t = i / 6.0;
      final sx = w * (0.28 + t * 0.42);
      final sy = h * (0.48 + math.sin(t * math.pi) * 0.12);
      canvas.drawOval(
        Rect.fromCenter(center: Offset(sx, sy), width: 16, height: 9),
        stonePaint,
      );
    }

    // 5. Kyoto Hinoki Pagoda Pavilions positioned on isometric terraces
    final spots = [
      Offset(w * 0.50, h * 0.36),
      Offset(w * 0.26, h * 0.52),
      Offset(w * 0.74, h * 0.56),
      Offset(w * 0.48, h * 0.68),
    ];
    for (var i = 0; i < spots.length; i++) {
      final label = i < repos.length ? repos[i].id : null;
      _drawPagoda(canvas, spots[i], label);
    }

    // 6. Crimson maples & cedar pines
    final trees = [
      (Offset(w * 0.14, h * 0.30), const Color(0xFFB73E2A)),
      (Offset(w * 0.84, h * 0.28), const Color(0xFF3C6738)),
      (Offset(w * 0.18, h * 0.78), const Color(0xFFC86A28)),
      (Offset(w * 0.82, h * 0.78), const Color(0xFFB73E2A)),
      (Offset(w * 0.36, h * 0.20), const Color(0xFF3C6738)),
    ];
    for (final (pos, col) in trees) {
      canvas.drawCircle(
        pos.translate(0, 6),
        14,
        Paint()..color = Colors.black.withValues(alpha: 0.18),
      );
      canvas.drawCircle(pos, 15, Paint()..color = col);
      canvas.drawCircle(
        pos.translate(-4, -4),
        7,
        Paint()..color = Colors.white.withValues(alpha: 0.14),
      );
    }
  }

  void _drawPagoda(Canvas canvas, Offset c, String? label) {
    // Stone plinth diamond
    final plinth = Path()
      ..moveTo(c.dx, c.dy + 18)
      ..lineTo(c.dx + 34, c.dy)
      ..lineTo(c.dx, c.dy - 16)
      ..lineTo(c.dx - 34, c.dy)
      ..close();
    canvas.drawPath(
      plinth,
      Paint()..color = isDark ? const Color(0xFF3B3935) : const Color(0xFFDAD4C8),
    );

    // Timber walls with warm lantern glow
    canvas.drawRect(
      Rect.fromCenter(center: c.translate(0, -10), width: 34, height: 18),
      Paint()..color = const Color(0xFF6B4423),
    );
    canvas.drawRect(
      Rect.fromCenter(center: c.translate(0, -10), width: 14, height: 10),
      Paint()..color = const Color(0xFFF6C667),
    );

    // Two-tier curved dark slate hinoki roof
    final roof1 = Path()
      ..moveTo(c.dx, c.dy - 30)
      ..lineTo(c.dx + 28, c.dy - 14)
      ..lineTo(c.dx - 28, c.dy - 14)
      ..close();
    canvas.drawPath(roof1, Paint()..color = const Color(0xFF2B343D));

    final roof2 = Path()
      ..moveTo(c.dx, c.dy - 42)
      ..lineTo(c.dx + 19, c.dy - 26)
      ..lineTo(c.dx - 19, c.dy - 26)
      ..close();
    canvas.drawPath(roof2, Paint()..color = const Color(0xFF212930));

    if (label != null) {
      final tp = TextPainter(
        text: TextSpan(
          text: label,
          style: TextStyle(
            color: isDark ? const Color(0xFFF3EEE6) : const Color(0xFF1F1B17),
            fontSize: 11,
            fontWeight: FontWeight.w700,
          ),
        ),
        textDirection: TextDirection.ltr,
      )..layout(maxWidth: 110);
      final pill = RRect.fromRectAndRadius(
        Rect.fromCenter(
          center: c.translate(0, -52),
          width: tp.width + 14,
          height: tp.height + 6,
        ),
        const Radius.circular(999),
      );
      canvas.drawRRect(
        pill,
        Paint()
          ..color = (isDark ? const Color(0xFF1D1B18) : const Color(0xFFFAF7F1))
              .withValues(alpha: 0.92),
      );
      tp.paint(canvas, Offset(c.dx - tp.width / 2, c.dy - 52 - tp.height / 2));
    }
  }

  @override
  bool shouldRepaint(covariant _KyotoVillagePainter oldDelegate) =>
      oldDelegate.isDark != isDark || oldDelegate.repos.length != repos.length;
}

class _SectionHeading extends StatelessWidget {
  const _SectionHeading({required this.title, this.trailing = ''});

  final String title;
  final String trailing;

  @override
  Widget build(BuildContext context) {
    final colors = context.canopy;
    return Padding(
      padding: const EdgeInsets.fromLTRB(16, 16, 16, 8),
      child: Row(
        mainAxisAlignment: MainAxisAlignment.spaceBetween,
        children: [
          Flexible(
            child: Text(
              title,
              style: Theme.of(context).textTheme.titleMedium?.copyWith(
                    fontWeight: FontWeight.w700,
                  ),
            ),
          ),
          if (trailing.isNotEmpty)
            Text(
              trailing,
              style: TextStyle(color: colors.muted, fontSize: 13),
            ),
        ],
      ),
    );
  }
}

class _RepoRow extends StatelessWidget {
  const _RepoRow({required this.repo});

  final RepoStatus repo;

  @override
  Widget build(BuildContext context) {
    final colors = context.canopy;
    return Padding(
      padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 10),
      child: Wrap(
        spacing: 8,
        runSpacing: 2,
        alignment: WrapAlignment.spaceBetween,
        crossAxisAlignment: WrapCrossAlignment.center,
        children: [
          Text(
            repo.id,
            style: const TextStyle(fontWeight: FontWeight.w600, fontSize: 15),
          ),
          Text(
            '${repo.branch}${repo.dirty ? ' · mod' : ''}',
            style: TextStyle(
              color: repo.dirty ? colors.p1 : colors.muted,
              fontFamily: 'monospace',
              fontSize: 13,
            ),
          ),
        ],
      ),
    );
  }
}

class _WorkerRow extends StatelessWidget {
  const _WorkerRow({required this.worker});

  final SwarmWorker worker;

  @override
  Widget build(BuildContext context) {
    final colors = context.canopy;
    return Padding(
      padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 8),
      child: Wrap(
        spacing: 8,
        runSpacing: 2,
        alignment: WrapAlignment.spaceBetween,
        children: [
          Text(
            worker.name,
            style: const TextStyle(fontWeight: FontWeight.w600),
          ),
          Text(
            '${worker.repo} · ${worker.state}',
            style: TextStyle(
              color: worker.state == 'dq' ? colors.p0 : colors.muted,
              fontSize: 13,
            ),
          ),
        ],
      ),
    );
  }
}
