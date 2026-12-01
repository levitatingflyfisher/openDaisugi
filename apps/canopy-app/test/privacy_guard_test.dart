import 'dart:io';

import 'package:flutter_test/flutter_test.dart';

/// Privacy guard: ensures ZERO personal hostnames, home paths, real emails,
/// or real conversation UUIDs ever enter `lib/`, `test/`, or `pubspec.yaml`.
///
/// Extra private terms can optionally be supplied from a local non-repo file
/// via the `CANOPY_PRIVATE_TERMS_FILE` environment variable (supports either
/// plain one-literal-per-line files or `[word]` / `[literal]` / `[allow]`
/// firewall-terms files with `#` comments). When unset or absent, only the
/// general patterns below are checked.
class _PrivateTerm {
  const _PrivateTerm({
    required this.index,
    required this.term,
    required this.isWord,
    required this.pattern,
  });

  final int index;
  final String term;
  final bool isWord;
  final RegExp pattern;
}

class _AllowRule {
  const _AllowRule({
    required this.term,
    required this.pathPrefix,
    required this.regex,
  });

  final String term;
  final String pathPrefix;
  final RegExp regex;
}

class _LocalTerms {
  const _LocalTerms({
    required this.terms,
    required this.allows,
  });

  final List<_PrivateTerm> terms;
  final List<_AllowRule> allows;
}

_LocalTerms _loadOptionalPrivateTerms() {
  final path = Platform.environment['CANOPY_PRIVATE_TERMS_FILE'];
  if (path == null || path.trim().isEmpty) {
    return const _LocalTerms(terms: <_PrivateTerm>[], allows: <_AllowRule>[]);
  }
  final file = File(path.trim());
  if (!file.existsSync()) {
    return const _LocalTerms(terms: <_PrivateTerm>[], allows: <_AllowRule>[]);
  }
  final terms = <_PrivateTerm>[];
  final allows = <_AllowRule>[];
  var section = 'literal';
  var idx = 0;
  for (final raw in file.readAsLinesSync()) {
    final line = raw.trim();
    if (line.isEmpty || line.startsWith('#')) {
      continue;
    }
    if (line.startsWith('[') && line.endsWith(']')) {
      section = line.substring(1, line.length - 1).trim().toLowerCase();
      continue;
    }
    if (section == 'allow') {
      final parts = line.split('|');
      if (parts.length >= 3) {
        var rawRegex = parts.sublist(2).join('|');
        var caseSensitive = true;
        if (rawRegex.startsWith('(?i)')) {
          rawRegex = rawRegex.substring(4);
          caseSensitive = false;
        }
        try {
          allows.add(
            _AllowRule(
              term: parts[0].toLowerCase(),
              pathPrefix: parts[1],
              regex: RegExp(rawRegex, caseSensitive: caseSensitive),
            ),
          );
        } on FormatException {
          // Ignore non-Dart regex dialect entries in external allowlists.
        }
      }
      continue;
    }
    idx += 1;
    final isWord = section == 'word';
    final escaped = RegExp.escape(line);
    terms.add(
      _PrivateTerm(
        index: idx,
        term: line.toLowerCase(),
        isWord: isWord,
        pattern: RegExp(isWord ? r'\b' + escaped + r'\b' : escaped, caseSensitive: false),
      ),
    );
  }
  return _LocalTerms(terms: terms, allows: allows);
}

void main() {
  final personalPatterns = <RegExp>[
    // Real Tailscale tailnet names (hex tailXXXXX.ts.net or non-placeholder *.ts.net).
    RegExp(r'\btail[0-9a-f]{5,}\.ts\.net\b', caseSensitive: false),
    RegExp(
      r'\b[a-zA-Z0-9-]+\.(?!example\.ts\.net\b|tail\.ts\.net\b|tailnet\.ts\.net\b)[a-zA-Z0-9-]+\.ts\.net\b',
      caseSensitive: false,
    ),
    // Hardcoded local home directory paths.
    RegExp(r'/(?:home|Users)/[a-zA-Z0-9._-]+/'),
    // Real email addresses outside standard placeholder domains.
    RegExp(
      r'\b[a-zA-Z0-9._%+-]+@(?!example\.(?:com|org|net)\b|users\.noreply\.github\.com\b)[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}\b',
    ),
    // Real conversation or machine UUIDs.
    RegExp(
      r'\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b',
      caseSensitive: false,
    ),
  ];

  test('lib/, test/, and pubspec.yaml contain zero personal paths, hostnames, emails, or real UUIDs', () {
    final files = <File>[
      File('pubspec.yaml'),
    ];
    for (final dirName in const ['lib', 'test']) {
      final dir = Directory(dirName);
      expect(dir.existsSync(), isTrue, reason: 'Expected $dirName/ to exist');
      for (final entity in dir.listSync(recursive: true)) {
        if (entity is File && entity.path.endsWith('.dart')) {
          files.add(entity);
        }
      }
    }

    final localTerms = _loadOptionalPrivateTerms();
    final violations = <String>[];
    for (final file in files) {
      final text = file.readAsStringSync();
      final lines = text.split('\n');
      for (final entry in localTerms.terms) {
        for (var lineIdx = 0; lineIdx < lines.length; lineIdx++) {
          final line = lines[lineIdx];
          if (!entry.pattern.hasMatch(line)) {
            continue;
          }
          final repoRelPath = 'apps/canopy-app/${file.path}';
          final allowed = entry.isWord &&
              localTerms.allows.any(
                (rule) =>
                    rule.term == entry.term &&
                    (file.path.startsWith(rule.pathPrefix) ||
                        repoRelPath.startsWith(rule.pathPrefix)) &&
                    rule.regex.hasMatch(line),
              );
          if (!allowed) {
            violations.add(
              '${file.path}:${lineIdx + 1}: matched private-terms entry #${entry.index} (len=${entry.term.length})',
            );
          }
        }
      }
      for (final pattern in personalPatterns) {
        final m = pattern.firstMatch(text);
        if (m != null) {
          violations.add('${file.path}: matched ${pattern.pattern} -> "${m.group(0)}"');
        }
      }
    }

    expect(
      violations,
      isEmpty,
      reason: 'Privacy guard failed:\n${violations.join('\n')}',
    );
  });
}
