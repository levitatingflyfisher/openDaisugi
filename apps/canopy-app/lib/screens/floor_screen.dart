import 'package:flutter/material.dart';

import '../models/canopy_models.dart';
import '../state/canopy_controller.dart';
import '../theme/canopy_theme.dart';

/// Floor tab: live view of repos, active swarms, Pando memory branches,
/// and 1-tap launch into the AAA Isometric Web Canvas (`http://<host>:8096/`).
class FloorScreen extends StatefulWidget {
  const FloorScreen({super.key, required this.controller});

  final CanopyController controller;

  @override
  State<FloorScreen> createState() => _FloorScreenState();
}

class _FloorScreenState extends State<FloorScreen> {
  final TextEditingController _swarmNoteController = TextEditingController();

  String _formatCeiling(int tokens) {
    if (tokens >= 1000000) {
      final m = tokens / 1000000.0;
      return m == m.roundToDouble() ? '${m.round()}M' : '${m.toStringAsFixed(1)}M';
    }
    return '${(tokens / 1000).round()}k';
  }

  @override
  void dispose() {
    _swarmNoteController.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final c = widget.controller;
    final colors = context.canopy;
    final state = c.state;
    final swarm = c.swarm;

    return RefreshIndicator(
      onRefresh: c.refreshAll,
      child: ListView(
        padding: const EdgeInsets.only(bottom: 32),
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 16, 16, 16),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                Text(
                  'Kyoto Workshop Floor',
                  style: Theme.of(context).textTheme.titleLarge?.copyWith(
                        fontWeight: FontWeight.w700,
                      ),
                ),
                const SizedBox(height: 6),
                Text(
                  'Open the live AAA Isometric Web Canvas on your host daemon, or inspect repos, swarms, and Pando memory branches below.',
                  style: TextStyle(color: colors.muted, height: 1.4),
                ),
                const SizedBox(height: 14),
                FilledButton.icon(
                  key: const Key('open-isometric-floor-btn'),
                  style: FilledButton.styleFrom(
                    minimumSize: const Size.fromHeight(52),
                  ),
                  onPressed: c.openIsometricFloor,
                  icon: const Icon(Icons.open_in_browser),
                  label: Text('Open AAA Floor (${c.config.floorCanvasUrl})'),
                ),
              ],
            ),
          ),
          const Divider(),
          // Repos Section
          _SectionHeading(
            title: 'Workshop Repos',
            trailing: '${state?.repos.length ?? 0} tracked',
          ),
          if (state == null || state.repos.isEmpty)
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 0, 16, 16),
              child: Text(
                'No repositories reported yet. Pull to refresh or check Connect.',
                style: TextStyle(color: colors.muted),
              ),
            )
          else
            ...state.repos.map((repo) => _RepoRow(repo: repo)),
          const Divider(),
          // Active Swarms Section
          _SectionHeading(
            title: 'Active Swarms',
            trailing: '${swarm?.workers.length ?? 0} workers',
          ),
          if (swarm != null && swarm.workers.isNotEmpty)
            ...swarm.workers.map((w) => _WorkerRow(worker: w))
          else
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 0, 16, 12),
              child: Text(
                'No active swarm workers right now.',
                style: TextStyle(color: colors.muted),
              ),
            ),
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 8, 16, 16),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                OutlinedButton.icon(
                  key: const Key('trigger-dryrun-swarm-btn'),
                  onPressed: c.launchDryRunSwarm,
                  icon: const Icon(Icons.hub_outlined, size: 18),
                  label: const Text('Trigger Dry-Run Swarm Wave'),
                ),
                const SizedBox(height: 10),
                Row(
                  children: [
                    Expanded(
                      child: TextField(
                        key: const Key('swarm-note-field'),
                        controller: _swarmNoteController,
                        decoration: const InputDecoration(
                          hintText: 'Post message to #swarm…',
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
              ],
            ),
          ),
          const Divider(),
          // Pando Memory Branches Section
          _SectionHeading(
            title: 'Pando Memory & Router',
            trailing: state != null
                ? '${state.router.cacheHitPct.toStringAsFixed(1)}% cache'
                : '',
          ),
          if (state != null)
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 4, 16, 16),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    'Store: ${state.pando.store} · ${state.pando.nodes} nodes · ${state.pando.rootHash}',
                    style: TextStyle(color: colors.muted),
                  ),
                  const SizedBox(height: 8),
                  Text(
                    'Router: tier ${state.router.activeTier} · ${state.router.compiledPathways} compiled pathways · ${_formatCeiling(state.router.contextCeiling)} ceiling',
                    style: TextStyle(color: colors.muted),
                  ),
                  const SizedBox(height: 10),
                  ...state.pando.branches.map(
                    (branch) => Padding(
                      padding: const EdgeInsets.symmetric(vertical: 6),
                      child: Row(
                        children: [
                          Icon(Icons.account_tree_outlined,
                              size: 18, color: colors.accent),
                          const SizedBox(width: 10),
                          Expanded(
                            child: Text(
                              branch,
                              style: const TextStyle(
                                fontFamily: 'monospace',
                                fontWeight: FontWeight.w500,
                              ),
                            ),
                          ),
                        ],
                      ),
                    ),
                  ),
                ],
              ),
            ),
        ],
      ),
    );
  }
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
      child: Wrap(
        spacing: 8,
        runSpacing: 4,
        alignment: WrapAlignment.spaceBetween,
        crossAxisAlignment: WrapCrossAlignment.center,
        children: [
          Text(
            title,
            style: Theme.of(context).textTheme.titleMedium?.copyWith(
                  fontWeight: FontWeight.w700,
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
    final statusColor = switch (repo.status) {
      'working' => colors.accent,
      'blocked' => colors.p0,
      'done' => colors.accent,
      _ => colors.muted,
    };

    return Padding(
      padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 10),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Wrap(
            spacing: 8,
            runSpacing: 4,
            crossAxisAlignment: WrapCrossAlignment.center,
            children: [
              Text(
                repo.id,
                style: const TextStyle(fontWeight: FontWeight.w600, fontSize: 15),
              ),
              Text(
                repo.status,
                style: TextStyle(
                  color: statusColor,
                  fontWeight: FontWeight.w600,
                  fontSize: 12,
                ),
              ),
              if (repo.dirty)
                Text(
                  'modified',
                  style: TextStyle(color: colors.p1, fontSize: 12),
                ),
            ],
          ),
          const SizedBox(height: 3),
          Text(
            'branch ${repo.branch} · ${repo.activeAgents} active agent${repo.activeAgents == 1 ? '' : 's'}',
            style: TextStyle(color: colors.muted, fontSize: 13),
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
      padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 10),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Wrap(
            spacing: 8,
            runSpacing: 4,
            children: [
              Text(
                worker.name,
                style: const TextStyle(fontWeight: FontWeight.w600),
              ),
              Text(
                worker.state,
                style: TextStyle(
                  color: worker.state == 'dq' ? colors.p0 : colors.accent,
                  fontWeight: FontWeight.w600,
                  fontSize: 12,
                ),
              ),
            ],
          ),
          const SizedBox(height: 3),
          Text(
            '${worker.model} · ${worker.repo} · #${worker.lastSeq}',
            style: TextStyle(color: colors.muted, fontSize: 13),
          ),
        ],
      ),
    );
  }
}
