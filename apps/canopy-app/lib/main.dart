import 'package:flutter/material.dart';

import 'screens/chat_screen.dart';
import 'screens/connect_screen.dart';
import 'screens/floor_screen.dart';
import 'screens/inbox_screen.dart';
import 'services/platform_bridge.dart';
import 'state/canopy_controller.dart';
import 'theme/canopy_theme.dart';

void main() {
  WidgetsFlutterBinding.ensureInitialized();
  final controller = CanopyController(platform: NativeCanopyPlatformBridge());
  controller.init();
  runApp(CanopyApp(controller: controller));
}

class CanopyApp extends StatelessWidget {
  const CanopyApp({super.key, required this.controller});

  final CanopyController controller;

  @override
  Widget build(BuildContext context) {
    return MaterialApp(
      title: 'Canopy',
      debugShowCheckedModeBanner: false,
      theme: buildCanopyTheme(Brightness.light),
      darkTheme: buildCanopyTheme(Brightness.dark),
      themeMode: ThemeMode.system,
      home: CanopyHomeShell(controller: controller),
    );
  }
}

class CanopyHomeShell extends StatelessWidget {
  const CanopyHomeShell({super.key, required this.controller});

  final CanopyController controller;

  static const _titles = ['Inbox', 'Chat', 'Floor', 'Connect'];

  @override
  Widget build(BuildContext context) {
    return ListenableBuilder(
      listenable: controller,
      builder: (context, _) {
        final colors = context.canopy;
        final tab = controller.selectedTab;
        final p0Count = controller.state?.triageCounts['P0'] ?? 0;

        return Scaffold(
          appBar: AppBar(
            title: Text(_titles[tab]),
            actions: [
              Padding(
                padding: const EdgeInsets.only(right: 8),
                child: TextButton(
                  key: const Key('mode-indicator-btn'),
                  onPressed: () => controller.selectTab(3),
                  child: Text(
                    controller.config.sandboxDemoMode
                        ? 'Sandbox'
                        : (controller.health == ConnectionHealth.connected
                            ? 'Live'
                            : 'Offline'),
                    style: TextStyle(
                      color: controller.health == ConnectionHealth.error
                          ? colors.p0
                          : colors.accent,
                      fontWeight: FontWeight.w700,
                    ),
                  ),
                ),
              ),
            ],
            bottom: PreferredSize(
              preferredSize: const Size.fromHeight(1),
              child: Divider(color: colors.hairline),
            ),
          ),
          body: Column(
            children: [
              if (controller.statusNotice != null)
                Material(
                  color: colors.surfaceTint,
                  child: Padding(
                    padding: const EdgeInsets.symmetric(
                      horizontal: 16,
                      vertical: 8,
                    ),
                    child: Row(
                      children: [
                        Expanded(
                          child: Text(
                            controller.statusNotice!,
                            style: TextStyle(
                              color: colors.ink,
                              fontSize: 13,
                              fontWeight: FontWeight.w500,
                            ),
                          ),
                        ),
                        IconButton(
                          tooltip: 'Dismiss notice',
                          constraints: const BoxConstraints(
                            minWidth: 48,
                            minHeight: 48,
                          ),
                          icon: const Icon(Icons.close, size: 18),
                          onPressed: controller.clearNotice,
                        ),
                      ],
                    ),
                  ),
                ),
              Expanded(
                child: IndexedStack(
                  // The question takes the body until it is answered; the tabs
                  // keep what was typed in them.
                  index: controller.plainHttpQuestion != null ? 4 : tab,
                  children: [
                    InboxScreen(controller: controller),
                    ChatScreen(controller: controller),
                    FloorScreen(controller: controller),
                    ConnectScreen(controller: controller),
                    _PlainHttpQuestion(controller: controller),
                  ],
                ),
              ),
            ],
          ),
          bottomNavigationBar: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              Divider(color: colors.hairline),
              NavigationBar(
                selectedIndex: tab,
                onDestinationSelected: controller.selectTab,
                destinations: [
                  NavigationDestination(
                    icon: Badge(
                      isLabelVisible: p0Count > 0,
                      label: Text('$p0Count'),
                      child: const Icon(Icons.inbox_outlined),
                    ),
                    selectedIcon: Badge(
                      isLabelVisible: p0Count > 0,
                      label: Text('$p0Count'),
                      child: const Icon(Icons.inbox),
                    ),
                    label: 'Inbox',
                  ),
                  const NavigationDestination(
                    icon: Icon(Icons.chat_bubble_outline),
                    selectedIcon: Icon(Icons.chat_bubble),
                    label: 'Chat',
                  ),
                  const NavigationDestination(
                    icon: Icon(Icons.grid_view_outlined),
                    selectedIcon: Icon(Icons.grid_view),
                    label: 'Floor',
                  ),
                  const NavigationDestination(
                    icon: Icon(Icons.hub_outlined),
                    selectedIcon: Icon(Icons.hub),
                    label: 'Connect',
                  ),
                ],
              ),
            ],
          ),
        );
      },
    );
  }
}

class _PlainHttpQuestion extends StatelessWidget {
  const _PlainHttpQuestion({required this.controller});

  final CanopyController controller;

  @override
  Widget build(BuildContext context) {
    final question = controller.plainHttpQuestion;
    if (question == null) return const SizedBox.shrink();
    return ListView(
      padding: const EdgeInsets.all(16),
      children: [
        Text(
          question.message,
          key: const Key('plain-http-question'),
          style: Theme.of(context).textTheme.bodyLarge,
        ),
        const SizedBox(height: 16),
        OverflowBar(
          alignment: MainAxisAlignment.end,
          overflowAlignment: OverflowBarAlignment.end,
          spacing: 8,
          children: [
            TextButton(
              key: const Key('plain-http-cancel'),
              onPressed: controller.cancelPlainHttp,
              child: const Text('Cancel'),
            ),
            TextButton(
              key: const Key('plain-http-connect'),
              onPressed: controller.connectOverPlainHttp,
              child: const Text('Connect anyway'),
            ),
          ],
        ),
      ],
    );
  }
}
