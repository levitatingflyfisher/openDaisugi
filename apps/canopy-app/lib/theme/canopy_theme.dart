import 'package:flutter/material.dart';

class CanopyColors extends ThemeExtension<CanopyColors> {
  const CanopyColors({
    required this.paper,
    required this.surfaceTint,
    required this.ink,
    required this.muted,
    required this.hairline,
    required this.accent,
    required this.onAccent,
    required this.p0,
    required this.p1,
    required this.p2,
  });

  final Color paper;
  final Color surfaceTint;
  final Color ink;
  final Color muted;
  final Color hairline;
  final Color accent;
  final Color onAccent;
  final Color p0;
  final Color p1;
  final Color p2;

  static const light = CanopyColors(
    paper: Color(0xFFFAF6EE),
    surfaceTint: Color(0xFFF2ECE0),
    ink: Color(0xFF1E231E),
    muted: Color(0xFF535D54),
    hairline: Color(0xFFE2DACB),
    accent: Color(0xFFB54822),
    onAccent: Color(0xFFFFFFFF),
    p0: Color(0xFFB54822),
    p1: Color(0xFF9A6515),
    p2: Color(0xFF246858),
  );

  static const dark = CanopyColors(
    paper: Color(0xFF171513),
    surfaceTint: Color(0xFF221F1C),
    ink: Color(0xFFF3EEE6),
    muted: Color(0xFFB8AFA3),
    hairline: Color(0xFF342E28),
    accent: Color(0xFFDE6D43),
    onAccent: Color(0xFF1A0D08),
    p0: Color(0xFFF08072),
    p1: Color(0xFFE3B35C),
    p2: Color(0xFF68B48D),
  );

  Color priorityColor(String priority) => switch (priority) {
        'P0' => p0,
        'P1' => p1,
        _ => p2,
      };

  @override
  CanopyColors copyWith({
    Color? paper,
    Color? surfaceTint,
    Color? ink,
    Color? muted,
    Color? hairline,
    Color? accent,
    Color? onAccent,
    Color? p0,
    Color? p1,
    Color? p2,
  }) {
    return CanopyColors(
      paper: paper ?? this.paper,
      surfaceTint: surfaceTint ?? this.surfaceTint,
      ink: ink ?? this.ink,
      muted: muted ?? this.muted,
      hairline: hairline ?? this.hairline,
      accent: accent ?? this.accent,
      onAccent: onAccent ?? this.onAccent,
      p0: p0 ?? this.p0,
      p1: p1 ?? this.p1,
      p2: p2 ?? this.p2,
    );
  }

  @override
  CanopyColors lerp(ThemeExtension<CanopyColors>? other, double t) {
    if (other is! CanopyColors) return this;
    return CanopyColors(
      paper: Color.lerp(paper, other.paper, t)!,
      surfaceTint: Color.lerp(surfaceTint, other.surfaceTint, t)!,
      ink: Color.lerp(ink, other.ink, t)!,
      muted: Color.lerp(muted, other.muted, t)!,
      hairline: Color.lerp(hairline, other.hairline, t)!,
      accent: Color.lerp(accent, other.accent, t)!,
      onAccent: Color.lerp(onAccent, other.onAccent, t)!,
      p0: Color.lerp(p0, other.p0, t)!,
      p1: Color.lerp(p1, other.p1, t)!,
      p2: Color.lerp(p2, other.p2, t)!,
    );
  }
}

extension CanopyThemeContext on BuildContext {
  CanopyColors get canopy =>
      Theme.of(this).extension<CanopyColors>() ?? CanopyColors.light;
}

ThemeData buildCanopyTheme(Brightness brightness) {
  final isDark = brightness == Brightness.dark;
  final palette = isDark ? CanopyColors.dark : CanopyColors.light;

  final colorScheme = ColorScheme(
    brightness: brightness,
    primary: palette.accent,
    onPrimary: palette.onAccent,
    secondary: palette.accent,
    onSecondary: palette.onAccent,
    error: palette.p0,
    onError: isDark ? const Color(0xFF1F0907) : Colors.white,
    surface: palette.paper,
    onSurface: palette.ink,
    surfaceContainerHighest: palette.surfaceTint,
    outline: palette.hairline,
  );

  return ThemeData(
    useMaterial3: true,
    brightness: brightness,
    colorScheme: colorScheme,
    scaffoldBackgroundColor: palette.paper,
    extensions: [palette],
    dividerTheme: DividerThemeData(
      color: palette.hairline,
      thickness: 1,
      space: 1,
    ),
    appBarTheme: AppBarTheme(
      backgroundColor: palette.paper,
      foregroundColor: palette.ink,
      elevation: 0,
      scrolledUnderElevation: 0,
      centerTitle: false,
      titleTextStyle: TextStyle(
        color: palette.ink,
        fontSize: 20,
        fontWeight: FontWeight.w600,
        letterSpacing: -0.3,
      ),
    ),
    navigationBarTheme: NavigationBarThemeData(
      backgroundColor: palette.paper,
      surfaceTintColor: Colors.transparent,
      indicatorColor: palette.accent.withValues(alpha: isDark ? 0.24 : 0.14),
      height: 72,
      labelBehavior: NavigationDestinationLabelBehavior.alwaysShow,
      iconTheme: WidgetStateProperty.resolveWith((states) {
        final selected = states.contains(WidgetState.selected);
        return IconThemeData(
          color: selected ? palette.accent : palette.muted,
          size: 24,
        );
      }),
      labelTextStyle: WidgetStateProperty.resolveWith((states) {
        final selected = states.contains(WidgetState.selected);
        return TextStyle(
          color: selected ? palette.accent : palette.muted,
          fontSize: 12,
          fontWeight: selected ? FontWeight.w600 : FontWeight.w500,
        );
      }),
    ),
    filledButtonTheme: FilledButtonThemeData(
      style: FilledButton.styleFrom(
        minimumSize: const Size(48, 48),
        backgroundColor: palette.accent,
        foregroundColor: palette.onAccent,
        shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(10)),
        textStyle: const TextStyle(fontWeight: FontWeight.w600, fontSize: 15),
      ),
    ),
    outlinedButtonTheme: OutlinedButtonThemeData(
      style: OutlinedButton.styleFrom(
        minimumSize: const Size(48, 48),
        foregroundColor: palette.ink,
        side: BorderSide(color: palette.hairline),
        shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(10)),
        textStyle: const TextStyle(fontWeight: FontWeight.w500, fontSize: 14),
      ),
    ),
    textButtonTheme: TextButtonThemeData(
      style: TextButton.styleFrom(
        minimumSize: const Size(48, 48),
        foregroundColor: palette.accent,
        textStyle: const TextStyle(fontWeight: FontWeight.w600, fontSize: 14),
      ),
    ),
    inputDecorationTheme: InputDecorationTheme(
      filled: true,
      fillColor: palette.surfaceTint,
      contentPadding: const EdgeInsets.symmetric(horizontal: 14, vertical: 14),
      border: OutlineInputBorder(
        borderRadius: BorderRadius.circular(10),
        borderSide: BorderSide(color: palette.hairline),
      ),
      enabledBorder: OutlineInputBorder(
        borderRadius: BorderRadius.circular(10),
        borderSide: BorderSide(color: palette.hairline),
      ),
      focusedBorder: OutlineInputBorder(
        borderRadius: BorderRadius.circular(10),
        borderSide: BorderSide(color: palette.accent, width: 1.5),
      ),
    ),
  );
}
