import 'package:flutter/material.dart';

import 'screens/unified_canopy_screen.dart';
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

/// Single unified spatial shell (zero Inbox / Chat / Floor / Connect bottom tabs).
class CanopyHomeShell extends StatelessWidget {
  const CanopyHomeShell({super.key, required this.controller});

  final CanopyController controller;

  @override
  Widget build(BuildContext context) {
    return ListenableBuilder(
      listenable: controller,
      builder: (context, _) {
        if (controller.plainHttpQuestion != null) {
          return Scaffold(
            appBar: AppBar(title: const Text('Canopy')),
            body: _PlainHttpQuestion(controller: controller),
          );
        }
        return Scaffold(
          body: UnifiedCanopyScreen(controller: controller),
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
