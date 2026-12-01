import 'package:flutter/material.dart';

import '../models/canopy_models.dart';
import '../state/canopy_controller.dart';
import '../theme/canopy_theme.dart';

/// Inbox tab: single job is scanning and acting on P0/P1/P2 unified
/// singleplayer + Willow multiplayer stream items one-handed.
class InboxScreen extends StatefulWidget {
  const InboxScreen({super.key, required this.controller});

  final CanopyController controller;

  @override
  State<InboxScreen> createState() => _InboxScreenState();
}

class _InboxScreenState extends State<InboxScreen> {
  late final TextEditingController _searchController;

  @override
  void initState() {
    super.initState();
    _searchController = TextEditingController(text: widget.controller.searchQuery);
  }

  @override
  void dispose() {
    _searchController.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final c = widget.controller;
    final colors = context.canopy;
    final items = c.filteredInboxItems;
    final counts = c.state?.triageCounts ?? const {'P0': 0, 'P1': 0, 'P2': 0};

    return RefreshIndicator(
      onRefresh: c.refreshAll,
      child: CustomScrollView(
        slivers: [
          SliverToBoxAdapter(
            child: Padding(
              padding: const EdgeInsets.fromLTRB(16, 12, 16, 8),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  TextField(
                    key: const Key('inbox-search-field'),
                    controller: _searchController,
                    onChanged: c.setSearchQuery,
                    textInputAction: TextInputAction.search,
                    decoration: InputDecoration(
                      hintText: 'Search stream, rooms, or repos',
                      prefixIcon: const Icon(Icons.search, size: 20),
                      suffixIcon: c.searchQuery.isNotEmpty
                          ? IconButton(
                              tooltip: 'Clear search',
                              constraints: const BoxConstraints(
                                minWidth: 48,
                                minHeight: 48,
                              ),
                              icon: const Icon(Icons.close, size: 20),
                              onPressed: () {
                                _searchController.clear();
                                c.setSearchQuery('');
                              },
                            )
                          : null,
                    ),
                  ),
                  const SizedBox(height: 12),
                  SingleChildScrollView(
                    scrollDirection: Axis.horizontal,
                    child: Row(
                      children: [
                        _PriorityTab(
                          label: 'All',
                          selected: c.priorityFilter == 'ALL',
                          onTap: () => c.setPriorityFilter('ALL'),
                        ),
                        const SizedBox(width: 8),
                        _PriorityTab(
                          label: 'P0 (${counts['P0'] ?? 0})',
                          selected: c.priorityFilter == 'P0',
                          accentColor: colors.p0,
                          onTap: () => c.setPriorityFilter('P0'),
                        ),
                        const SizedBox(width: 8),
                        _PriorityTab(
                          label: 'P1 (${counts['P1'] ?? 0})',
                          selected: c.priorityFilter == 'P1',
                          accentColor: colors.p1,
                          onTap: () => c.setPriorityFilter('P1'),
                        ),
                        const SizedBox(width: 8),
                        _PriorityTab(
                          label: 'P2 (${counts['P2'] ?? 0})',
                          selected: c.priorityFilter == 'P2',
                          onTap: () => c.setPriorityFilter('P2'),
                        ),
                      ],
                    ),
                  ),
                ],
              ),
            ),
          ),
          const SliverToBoxAdapter(child: Divider()),
          if (c.errorMessage != null)
            SliverToBoxAdapter(
              child: _ErrorStrip(
                message: c.errorMessage!,
                onRetry: c.refreshAll,
                onSandbox: c.config.sandboxDemoMode ? null : c.enableSandboxDemoMode,
              ),
            ),
          if (c.loading && items.isEmpty)
            const SliverToBoxAdapter(
              child: Padding(
                padding: EdgeInsets.all(24),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    LinearProgressIndicator(),
                    SizedBox(height: 12),
                    Text('Syncing Canopy stream and Willow rooms…'),
                  ],
                ),
              ),
            )
          else if (items.isEmpty)
            SliverToBoxAdapter(
              child: Padding(
                padding: const EdgeInsets.fromLTRB(20, 32, 20, 32),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      c.searchQuery.isNotEmpty || c.priorityFilter != 'ALL'
                          ? 'No items match this filter'
                          : 'Stream is clear',
                      style: Theme.of(context).textTheme.titleMedium?.copyWith(
                            fontWeight: FontWeight.w600,
                          ),
                    ),
                    const SizedBox(height: 8),
                    Text(
                      c.searchQuery.isNotEmpty || c.priorityFilter != 'ALL'
                          ? 'Reset filters to see all P0, P1, and P2 updates.'
                          : 'Start a multimodal prompt in Chat or pull down to refresh.',
                      style: TextStyle(color: colors.muted),
                    ),
                    const SizedBox(height: 16),
                    Wrap(
                      spacing: 12,
                      runSpacing: 8,
                      children: [
                        if (c.searchQuery.isNotEmpty || c.priorityFilter != 'ALL')
                          OutlinedButton(
                            onPressed: () {
                              _searchController.clear();
                              c.setSearchQuery('');
                              c.setPriorityFilter('ALL');
                            },
                            child: const Text('Reset filters'),
                          ),
                        FilledButton(
                          onPressed: () => c.selectTab(1),
                          child: const Text('Open Chat'),
                        ),
                      ],
                    ),
                  ],
                ),
              ),
            )
          else
            SliverList.separated(
              itemCount: items.length,
              separatorBuilder: (context, index) => const Divider(),
              itemBuilder: (context, index) {
                final item = items[index];
                return _InboxRow(
                  item: item,
                  speaking: c.speakingItemId == item.id,
                  onReadAloud: () => c.toggleReadAloud(item),
                  onApprove: () => c.triageItem(item, 'approve'),
                  onReply: () => c.startReplyTo(item),
                  onSnooze: () => c.triageItem(item, 'snooze'),
                );
              },
            ),
          const SliverToBoxAdapter(child: SizedBox(height: 24)),
        ],
      ),
    );
  }
}

class _PriorityTab extends StatelessWidget {
  const _PriorityTab({
    required this.label,
    required this.selected,
    required this.onTap,
    this.accentColor,
  });

  final String label;
  final bool selected;
  final VoidCallback onTap;
  final Color? accentColor;

  @override
  Widget build(BuildContext context) {
    final colors = context.canopy;
    final activeColor = accentColor ?? colors.accent;
    return Material(
      color: selected ? activeColor.withValues(alpha: 0.14) : Colors.transparent,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(10),
        side: BorderSide(
          color: selected ? activeColor : colors.hairline,
          width: selected ? 1.5 : 1,
        ),
      ),
      child: InkWell(
        borderRadius: BorderRadius.circular(10),
        onTap: onTap,
        child: ConstrainedBox(
          constraints: const BoxConstraints(minHeight: 48, minWidth: 48),
          child: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 10),
            child: Center(
              child: Text(
                label,
                style: TextStyle(
                  color: selected ? activeColor : colors.ink,
                  fontWeight: selected ? FontWeight.w700 : FontWeight.w500,
                ),
              ),
            ),
          ),
        ),
      ),
    );
  }
}

class _InboxRow extends StatelessWidget {
  const _InboxRow({
    required this.item,
    required this.speaking,
    required this.onReadAloud,
    required this.onApprove,
    required this.onReply,
    required this.onSnooze,
  });

  final StreamItem item;
  final bool speaking;
  final VoidCallback onReadAloud;
  final VoidCallback onApprove;
  final VoidCallback onReply;
  final VoidCallback onSnooze;

  @override
  Widget build(BuildContext context) {
    final colors = context.canopy;
    final priColor = colors.priorityColor(item.priority);
    final isSnoozed = item.status == 'snoozed';

    return Padding(
      padding: const EdgeInsets.fromLTRB(16, 16, 16, 14),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Wrap(
            spacing: 8,
            runSpacing: 4,
            crossAxisAlignment: WrapCrossAlignment.center,
            children: [
              Text(
                item.priority,
                style: TextStyle(
                  color: priColor,
                  fontWeight: FontWeight.w700,
                  fontSize: 13,
                ),
              ),
              Text(
                '${item.room} · ${item.author}',
                style: TextStyle(
                  color: colors.muted,
                  fontSize: 13,
                  fontWeight: FontWeight.w500,
                ),
              ),
              if (item.status != 'unread' && item.status != 'read')
                Text(
                  item.status.toUpperCase(),
                  style: TextStyle(
                    color: colors.accent,
                    fontSize: 12,
                    fontWeight: FontWeight.w600,
                  ),
                ),
            ],
          ),
          const SizedBox(height: 6),
          Text(
            item.title,
            style: Theme.of(context).textTheme.titleMedium?.copyWith(
                  fontWeight: FontWeight.w600,
                  color: isSnoozed ? colors.muted : colors.ink,
                ),
          ),
          const SizedBox(height: 4),
          Text(
            item.body,
            style: Theme.of(context).textTheme.bodyMedium?.copyWith(
                  color: colors.muted,
                  height: 1.45,
                ),
          ),
          if (item.warden != null) ...[
            const SizedBox(height: 8),
            Text(
              'Warden ${item.warden!.verdict} · ${item.warden!.clause.isNotEmpty ? item.warden!.clause : item.warden!.mode} (${item.warden!.latencyMs.toStringAsFixed(1)} ms)',
              style: TextStyle(
                color: item.warden!.verdict == 'ask' ? colors.p0 : colors.accent,
                fontSize: 12,
                fontWeight: FontWeight.w600,
              ),
            ),
          ],
          const SizedBox(height: 12),
          Wrap(
            spacing: 8,
            runSpacing: 8,
            children: [
              OutlinedButton.icon(
                key: Key('read-aloud-${item.id}'),
                onPressed: onReadAloud,
                icon: Icon(
                  speaking ? Icons.stop_circle_outlined : Icons.volume_up_outlined,
                  size: 18,
                ),
                label: Text(speaking ? 'Stop' : 'Read Aloud'),
              ),
              if (item.isWardenAsk)
                FilledButton.icon(
                  key: Key('approve-${item.id}'),
                  onPressed: onApprove,
                  icon: const Icon(Icons.check, size: 18),
                  label: const Text('Approve'),
                ),
              OutlinedButton.icon(
                key: Key('reply-${item.id}'),
                onPressed: onReply,
                icon: const Icon(Icons.reply, size: 18),
                label: const Text('Reply'),
              ),
              TextButton.icon(
                key: Key('snooze-${item.id}'),
                onPressed: onSnooze,
                icon: const Icon(Icons.snooze, size: 18),
                label: Text(isSnoozed ? 'Snoozed' : 'Snooze'),
              ),
            ],
          ),
        ],
      ),
    );
  }
}

class _ErrorStrip extends StatelessWidget {
  const _ErrorStrip({
    required this.message,
    required this.onRetry,
    this.onSandbox,
  });

  final String message;
  final VoidCallback onRetry;
  final VoidCallback? onSandbox;

  @override
  Widget build(BuildContext context) {
    final colors = context.canopy;
    return Container(
      color: colors.surfaceTint,
      padding: const EdgeInsets.all(16),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(
            message,
            style: TextStyle(color: colors.p0, fontWeight: FontWeight.w600),
          ),
          const SizedBox(height: 10),
          Wrap(
            spacing: 8,
            runSpacing: 8,
            children: [
              OutlinedButton(onPressed: onRetry, child: const Text('Retry')),
              if (onSandbox != null)
                FilledButton(
                  onPressed: onSandbox,
                  child: const Text('Use Sandbox Demo'),
                ),
            ],
          ),
        ],
      ),
    );
  }
}
