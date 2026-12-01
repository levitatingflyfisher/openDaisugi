import 'package:flutter/material.dart';

import '../models/canopy_models.dart';
import '../state/canopy_controller.dart';
import '../theme/canopy_theme.dart';

/// Connect tab: Tailscale/LAN host selector, built-in offline Sandbox Demo Mode,
/// pairing token, and connection diagnostics. Strictly anti-chipitis: plain
/// full-width rows separated by hairlines + a single-row thinking stepper.
class ConnectScreen extends StatefulWidget {
  const ConnectScreen({super.key, required this.controller});

  final CanopyController controller;

  @override
  State<ConnectScreen> createState() => _ConnectScreenState();
}

class _ConnectScreenState extends State<ConnectScreen> {
  static const List<String> _thinkingLevels = ['low', 'medium', 'high', 'xhigh'];

  late final TextEditingController _hostController;
  late final TextEditingController _portController;
  late final TextEditingController _tokenController;
  late bool _useHttps;
  late bool _obscureToken;
  String _preset = 'local';
  String? _txNetSuggestion;
  bool _isApkUrl = false;

  @override
  void initState() {
    super.initState();
    final cfg = widget.controller.config;
    _hostController = TextEditingController(text: cfg.host);
    _portController = TextEditingController(text: '${cfg.port}');
    _tokenController = TextEditingController(text: cfg.token);
    _useHttps = cfg.useHttps;
    _obscureToken = true;
    _preset = _inferPreset(cfg.host);
    _txNetSuggestion = ConnectionConfig.suggestTxNetFix(cfg.host);
    _isApkUrl = ConnectionConfig.looksLikeApkUrl(cfg.host);
    _hostController.addListener(_onHostChanged);
  }

  void _onHostChanged() {
    final raw = _hostController.text;
    final suggestion = ConnectionConfig.suggestTxNetFix(raw);
    final isApk = ConnectionConfig.looksLikeApkUrl(raw);
    final parsed = ConnectionConfig.parseHostInput(raw);
    final nextPreset = _inferPreset(parsed.host);
    if (suggestion != _txNetSuggestion ||
        isApk != _isApkUrl ||
        nextPreset != _preset) {
      setState(() {
        _txNetSuggestion = suggestion;
        _isApkUrl = isApk;
        _preset = nextPreset;
      });
    }
  }

  String _inferPreset(String host) {
    final h = host.trim().toLowerCase();
    if (h == '127.0.0.1' || h == 'localhost' || h == '::1' || h == '[::1]') {
      return 'local';
    }
    if (h.startsWith('100.') || h.endsWith('.ts.net') || h.endsWith('.tx.net')) {
      return 'tailscale';
    }
    return 'custom';
  }

  @override
  void dispose() {
    _hostController.removeListener(_onHostChanged);
    _hostController.dispose();
    _portController.dispose();
    _tokenController.dispose();
    super.dispose();
  }

  void _applyPreset(String preset) {
    setState(() {
      _preset = preset;
      if (preset == 'local') {
        _hostController.text = '127.0.0.1';
        _portController.text = '8096';
        _useHttps = false;
      } else if (preset == 'tailscale') {
        final cur = ConnectionConfig.parseHostInput(_hostController.text).host;
        if (cur == '127.0.0.1' || cur == 'localhost') {
          _hostController.clear();
        }
        if (_portController.text.trim().isEmpty) {
          _portController.text = '8096';
        }
      }
      _txNetSuggestion = ConnectionConfig.suggestTxNetFix(_hostController.text);
      _isApkUrl = ConnectionConfig.looksLikeApkUrl(_hostController.text);
    });
  }

  void _applyTxNetFix() {
    final fixed = _txNetSuggestion;
    if (fixed == null) return;
    _hostController.value = TextEditingValue(
      text: fixed,
      selection: TextSelection.collapsed(offset: fixed.length),
    );
  }

  Future<void> _saveAndTest() async {
    if (ConnectionConfig.looksLikeApkUrl(_hostController.text)) {
      if (!_isApkUrl) {
        setState(() => _isApkUrl = true);
      }
      return;
    }
    final parsed = ConnectionConfig.parseHostInput(_hostController.text);
    final effectiveHost = parsed.host.isEmpty ? '127.0.0.1' : parsed.host;
    final effectivePort =
        parsed.port ?? int.tryParse(_portController.text.trim()) ?? 8096;
    final effectiveHttps = parsed.useHttps ?? _useHttps;
    final effectiveToken =
        (parsed.token != null && parsed.token!.isNotEmpty)
            ? parsed.token!
            : _tokenController.text.trim();

    if (effectiveHost != _hostController.text ||
        '$effectivePort' != _portController.text ||
        effectiveHttps != _useHttps ||
        effectiveToken != _tokenController.text) {
      setState(() {
        _hostController.text = effectiveHost;
        _portController.text = '$effectivePort';
        _useHttps = effectiveHttps;
        _tokenController.text = effectiveToken;
        _txNetSuggestion = ConnectionConfig.suggestTxNetFix(effectiveHost);
        _preset = _inferPreset(effectiveHost);
      });
    }

    final next = widget.controller.config.copyWith(
      host: effectiveHost,
      port: effectivePort,
      useHttps: effectiveHttps,
      token: effectiveToken,
    );
    await widget.controller.updateConnection(next);
  }

  void _stepThinking(int delta) {
    final current = widget.controller.config.thinkingLevel;
    final idx = _thinkingLevels.indexOf(current);
    final nextIdx = ((idx < 0 ? 2 : idx) + delta).clamp(0, _thinkingLevels.length - 1);
    widget.controller.updateConnection(
      widget.controller.config.copyWith(thinkingLevel: _thinkingLevels[nextIdx]),
    );
  }

  @override
  Widget build(BuildContext context) {
    final c = widget.controller;
    final colors = context.canopy;
    final state = c.state;

    final statusLabel = switch (c.health) {
      ConnectionHealth.sandbox => 'Sandbox Demo Mode (Offline)',
      ConnectionHealth.connected => 'Connected to ${c.config.baseUrl}',
      ConnectionHealth.connecting => 'Connecting to ${c.config.baseUrl}…',
      ConnectionHealth.error => 'Connection unavailable',
    };

    return ListView(
      padding: const EdgeInsets.only(bottom: 32),
      children: [
        Padding(
          padding: const EdgeInsets.fromLTRB(16, 16, 16, 14),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(
                statusLabel,
                key: const Key('connect-status-label'),
                style: Theme.of(context).textTheme.titleMedium?.copyWith(
                      fontWeight: FontWeight.w700,
                      color: c.health == ConnectionHealth.error
                          ? colors.p0
                          : colors.accent,
                    ),
              ),
              const SizedBox(height: 6),
              if (state != null)
                Text(
                  'API ${state.version} · wire ${state.wire} · ${state.defaultModel} · Warden ${state.wardenMode}',
                  style: TextStyle(color: colors.muted, fontSize: 13),
                ),
              if (c.errorMessage != null) ...[
                const SizedBox(height: 6),
                Text(
                  c.errorMessage!,
                  style: TextStyle(color: colors.p0, fontSize: 13),
                ),
              ],
            ],
          ),
        ),
        const Divider(),
        SwitchListTile(
          key: const Key('sandbox-mode-switch'),
          contentPadding: const EdgeInsets.symmetric(horizontal: 16, vertical: 4),
          title: const Text(
            'Sandbox Demo Mode',
            style: TextStyle(fontWeight: FontWeight.w600),
          ),
          subtitle: Text(
            'Offline sample data',
            style: TextStyle(color: colors.muted),
          ),
          value: c.config.sandboxDemoMode,
          onChanged: (enabled) => c.updateConnection(
            c.config.copyWith(sandboxDemoMode: enabled),
          ),
        ),
        const Divider(),
        Padding(
          padding: const EdgeInsets.fromLTRB(16, 14, 16, 14),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              const Text(
                'Daemon Host',
                style: TextStyle(fontWeight: FontWeight.w600),
              ),
              const SizedBox(height: 10),
              SegmentedButton<String>(
                segments: const [
                  ButtonSegment(value: 'local', label: Text('Local')),
                  ButtonSegment(value: 'tailscale', label: Text('Tailscale')),
                  ButtonSegment(value: 'custom', label: Text('LAN')),
                ],
                selected: {_preset},
                onSelectionChanged: (set) => _applyPreset(set.first),
              ),
              const SizedBox(height: 14),
              TextField(
                key: const Key('connect-host-field'),
                controller: _hostController,
                keyboardType: TextInputType.url,
                autocorrect: false,
                decoration: const InputDecoration(
                  labelText: 'Host or URL',
                  hintText: 'host.tailnet.ts.net or 127.0.0.1',
                ),
              ),
              if (_isApkUrl) ...[
                const SizedBox(height: 8),
                Container(
                  key: const Key('apk-url-warning-banner'),
                  padding: const EdgeInsets.fromLTRB(12, 10, 12, 10),
                  decoration: BoxDecoration(
                    color: colors.surfaceTint,
                    border: Border.all(color: colors.p0),
                    borderRadius: BorderRadius.circular(10),
                  ),
                  child: Text(
                    ConnectionConfig.apkUrlWarningMessage,
                    style: TextStyle(
                      color: colors.p0,
                      fontWeight: FontWeight.w600,
                      fontSize: 13,
                    ),
                  ),
                ),
              ],
              if (_txNetSuggestion != null) ...[
                const SizedBox(height: 8),
                Container(
                  key: const Key('tx-net-hint-banner'),
                  padding: const EdgeInsets.fromLTRB(12, 10, 12, 10),
                  decoration: BoxDecoration(
                    color: colors.surfaceTint,
                    border: Border.all(color: colors.p1),
                    borderRadius: BorderRadius.circular(10),
                  ),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        'Did you mean .ts.net (Tailscale MagicDNS)?',
                        style: TextStyle(
                          color: colors.p1,
                          fontWeight: FontWeight.w600,
                          fontSize: 13,
                        ),
                      ),
                      const SizedBox(height: 8),
                      OutlinedButton.icon(
                        key: const Key('fix-tx-net-btn'),
                        onPressed: _applyTxNetFix,
                        icon: const Icon(Icons.auto_fix_high, size: 18),
                        label: const Text('Fix to .ts.net'),
                      ),
                    ],
                  ),
                ),
              ],
              const SizedBox(height: 12),
              TextField(
                key: const Key('connect-port-field'),
                controller: _portController,
                keyboardType: TextInputType.number,
                decoration: const InputDecoration(
                  labelText: 'Port',
                  hintText: '8096',
                ),
              ),
              const SizedBox(height: 12),
              TextField(
                key: const Key('connect-token-field'),
                controller: _tokenController,
                obscureText: _obscureToken,
                autocorrect: false,
                decoration: InputDecoration(
                  labelText: 'Pairing Token',
                  hintText: 'CANOPY_TOKEN or paste #token= URL above',
                  suffixIcon: IconButton(
                    tooltip: _obscureToken ? 'Show token' : 'Hide token',
                    constraints: const BoxConstraints(
                      minWidth: 48,
                      minHeight: 48,
                    ),
                    icon: Icon(
                      _obscureToken
                          ? Icons.visibility_outlined
                          : Icons.visibility_off_outlined,
                    ),
                    onPressed: () =>
                        setState(() => _obscureToken = !_obscureToken),
                  ),
                ),
              ),
            ],
          ),
        ),
        const Divider(),
        SwitchListTile(
          contentPadding: const EdgeInsets.symmetric(horizontal: 16, vertical: 4),
          title: const Text(
            'Use HTTPS / WSS',
            style: TextStyle(fontWeight: FontWeight.w600),
          ),
          subtitle: Text(
            'Tailscale HTTPS',
            style: TextStyle(color: colors.muted),
          ),
          value: _useHttps,
          onChanged: (v) => setState(() => _useHttps = v),
        ),
        const Divider(),
        // Single-row stepper for thinking_level (anti-chipitis!)
        Padding(
          padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 10),
          child: Wrap(
            spacing: 12,
            runSpacing: 8,
            alignment: WrapAlignment.spaceBetween,
            crossAxisAlignment: WrapCrossAlignment.center,
            children: [
              const Text(
                'Thinking Level',
                style: TextStyle(fontWeight: FontWeight.w600),
              ),
              Row(
                mainAxisSize: MainAxisSize.min,
                children: [
                  OutlinedButton(
                    key: const Key('thinking-minus-btn'),
                    onPressed: () => _stepThinking(-1),
                    child: const Text('−'),
                  ),
                  Padding(
                    padding: const EdgeInsets.symmetric(horizontal: 14),
                    child: Text(
                      c.config.thinkingLevel,
                      key: const Key('thinking-level-value'),
                      style: const TextStyle(
                        fontWeight: FontWeight.w700,
                        fontFamily: 'monospace',
                      ),
                    ),
                  ),
                  OutlinedButton(
                    key: const Key('thinking-plus-btn'),
                    onPressed: () => _stepThinking(1),
                    child: const Text('+'),
                  ),
                ],
              ),
            ],
          ),
        ),
        const Divider(),
        Padding(
          padding: const EdgeInsets.all(16),
          child: FilledButton(
            key: const Key('connect-save-btn'),
            style: FilledButton.styleFrom(
              minimumSize: const Size.fromHeight(52),
            ),
            onPressed: c.loading ? null : _saveAndTest,
            child: Text(
              c.config.sandboxDemoMode
                  ? 'Save Settings (Sandbox Active)'
                  : 'Test & Save Connection',
            ),
          ),
        ),
      ],
    );
  }
}
