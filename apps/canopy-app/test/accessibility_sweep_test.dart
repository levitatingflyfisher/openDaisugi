import 'package:canopy_app/main.dart';
import 'package:canopy_app/state/canopy_controller.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'widget_test.dart';

/// WCAG SC 1.4.10 Reflow at 320 CSS px and SC 1.4.4 200% text scaling
/// under BOTH linear and Android 14 non-linear text scaling curves.
const kNarrow = Size(320, 640);
const kMaxScale = 2.0;

class NonLinearTextScaler extends TextScaler {
  const NonLinearTextScaler(this.factor);

  final double factor;

  @override
  double scale(double fontSize) {
    final taper = (fontSize / 30.0).clamp(0.0, 1.0);
    final effective = factor - (factor - 1.0) * 0.3 * taper;
    return fontSize * effective;
  }

  @override
  double get textScaleFactor => factor;
}

void main() {
  final curves = <String, TextScaler>{
    'linear': const TextScaler.linear(kMaxScale),
    'android14-nonlinear': const NonLinearTextScaler(kMaxScale),
  };

  final tabs = ['Inbox', 'Chat', 'Floor', 'Connect'];

  for (var tabIndex = 0; tabIndex < tabs.length; tabIndex++) {
    final tabName = tabs[tabIndex];
    for (final curve in curves.entries) {
      testWidgets('$tabName survives 320dp at 2x (${curve.key})', (tester) async {
        tester.view.physicalSize = kNarrow;
        tester.view.devicePixelRatio = 1.0;
        addTearDown(tester.view.reset);

        final platform = FakePlatformBridge();
        final controller = CanopyController(platform: platform);
        await controller.init();
        controller.selectTab(tabIndex);
        addTearDown(controller.dispose);

        await tester.pumpWidget(
          MediaQuery(
            data: MediaQueryData(size: kNarrow, textScaler: curve.value),
            child: CanopyApp(controller: controller),
          ),
        );
        await tester.pumpAndSettle();

        expect(
          tester.takeException(),
          isNull,
          reason: '$tabName overflowed at 320dp under ${curve.key} 2x text scale',
        );
      });
    }
  }
}
