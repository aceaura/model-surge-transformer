/// 服务地址与管理密钥的本机持久化。
library;

import 'package:shared_preferences/shared_preferences.dart';

/// 管理面默认监听地址（仅 127.0.0.1 绑定，无转发面端口）。
const defaultBaseUrl = 'http://127.0.0.1:12348';

class Settings {
  const Settings({required this.baseUrl, required this.adminKey});

  final String baseUrl;
  final String adminKey;

  bool get complete => baseUrl.isNotEmpty && adminKey.isNotEmpty;

  static const empty = Settings(baseUrl: '', adminKey: '');
}

class SettingsStore {
  static const _baseUrlKey = 'mst_base_url';
  static const _adminKeyKey = 'mst_admin_key';

  Future<Settings> load() async {
    final prefs = await SharedPreferences.getInstance();
    return Settings(
      baseUrl: prefs.getString(_baseUrlKey) ?? defaultBaseUrl,
      adminKey: prefs.getString(_adminKeyKey) ?? '',
    );
  }

  Future<void> save(Settings settings) async {
    final prefs = await SharedPreferences.getInstance();
    await prefs.setString(_baseUrlKey, settings.baseUrl);
    await prefs.setString(_adminKeyKey, settings.adminKey);
  }
}