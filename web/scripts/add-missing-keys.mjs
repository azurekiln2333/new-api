import fs from 'node:fs/promises'
import path from 'node:path'

// Temporary reviewed translation input. Execute only in the hosted locale job.
const LOCALES_DIR = path.resolve('src/i18n/locales')

function stableStringify(obj) {
  return JSON.stringify(obj, null, 2) + '\n'
}

const newKeys = {
  en: {
    'Add channel models': 'Add channel models',
    'Per-minute averages in buckets of up to {{seconds}} seconds':
      'Per-minute averages in buckets of up to {{seconds}} seconds',
    'Coverage is unknown; totals may be incomplete.':
      'Coverage is unknown; totals may be incomplete.',
    'Totals include verified retained history; some older usage may be missing.':
      'Totals include verified retained history; some older usage may be missing.',
    'Totals are partial and may not include all usage.':
      'Totals are partial and may not include all usage.',
    'Previous-period coverage is incomplete; comparisons may be affected.':
      'Previous-period coverage is incomplete; comparisons may be affected.',
    'No verified usage data available': 'No verified usage data available',
    'Restore inheritance': 'Restore inheritance',
    'Invalid key model mapping': 'Invalid key model mapping',
    'Key mapping overrides the same source rule on the channel. Other rules inherit from the channel. Clear this list to restore inheritance.':
      'Key mapping overrides the same source rule on the channel. Other rules inherit from the channel. Clear this list to restore inheritance.',
    'Deployment default': 'Deployment default',
    'Leave blank to use the deployment default: environment setting, then build default, then {{repository}}.':
      'Leave blank to use the deployment default: environment setting, then build default, then {{repository}}.',
    'Load more': 'Load more',
    'Parsed numbers: {{count}}': 'Parsed numbers: {{count}}',
    'Change prompts': 'Change prompts',
    'Fingerprint preview is unavailable. Change prompts and try again.':
      'Fingerprint preview is unavailable. Change prompts and try again.',
    'Each prompt independently uses Chinese, English, Japanese, Korean, or French.':
      'Each prompt independently uses Chinese, English, Japanese, Korean, or French.',
    'The upstream provider rejected the request.':
      'The upstream provider rejected the request.',
    'The upstream provider reported a quota restriction.':
      'The upstream provider reported a quota restriction.',
    'The upstream provider is rate limiting requests.':
      'The upstream provider is rate limiting requests.',
    'The upstream provider is temporarily unavailable.':
      'The upstream provider is temporarily unavailable.',
    'The upstream provider returned an error.':
      'The upstream provider returned an error.',
    'a fingerprint preview is required': 'a fingerprint preview is required',
    'fingerprint preview is unavailable or expired':
      'fingerprint preview is unavailable or expired',
    'too many fingerprint previews; wait for one to expire':
      'too many fingerprint previews; wait for one to expire',
    'authenticated fingerprint owner is unavailable':
      'authenticated fingerprint owner is unavailable',
    'invalid fingerprint key selection': 'invalid fingerprint key selection',
    'the selected key is unavailable for this model':
      'the selected key is unavailable for this model',
    'fingerprint endpoint type is not supported':
      'fingerprint endpoint type is not supported',
    Postmortem: 'Postmortem',
    'No verified public status feed is available.':
      'No verified public status feed is available.',
    'The last successful fetch time is invalid.':
      'The last successful fetch time is invalid.',
    'The official feed request timed out.':
      'The official feed request timed out.',
    'The official feed hostname could not be resolved.':
      'The official feed hostname could not be resolved.',
    'The secure connection to the official feed failed.':
      'The secure connection to the official feed failed.',
    'The connection to the official feed could not be completed.':
      'The connection to the official feed could not be completed.',
    'The official feed returned an HTTP error.':
      'The official feed returned an HTTP error.',
    'The official feed response could not be validated.':
      'The official feed response could not be validated.',
    'The official feed address is invalid.':
      'The official feed address is invalid.',
    'The official feed redirect was rejected.':
      'The official feed redirect was rejected.',
    'The official feed response could not be read.':
      'The official feed response could not be read.',
    'The official feed response exceeded the size limit.':
      'The official feed response exceeded the size limit.',
    'Official feed data is unavailable.': 'Official feed data is unavailable.',
    'HTTP {{status}}': 'HTTP {{status}}',
    Fresh: 'Fresh',
    'Status data': 'Status data',
    'Last known status': 'Last known status',
    'No successful fetch yet.': 'No successful fetch yet.',
    Components: 'Components',
    'Active incidents': 'Active incidents',
    'No active incidents reported.': 'No active incidents reported.',
    'Active incident data is unavailable.':
      'Active incident data is unavailable.',
    'Recent incidents': 'Recent incidents',
    'Recent incident data is unavailable.':
      'Recent incident data is unavailable.',
    'No additional recent incidents reported.':
      'No additional recent incidents reported.',
    'History last successful fetch': 'History last successful fetch',
    'History last checked': 'History last checked',
    'Official feeds are cached for five minutes. Successful data older than thirty minutes is stale. Unverified feeds remain unavailable.':
      'Official feeds are cached for five minutes. Successful data older than thirty minutes is stale. Unverified feeds remain unavailable.',
    'Everyone except me': 'Everyone except me',
    'fingerprint request no longer matches the previewed prompt':
      'fingerprint request no longer matches the previewed prompt',
  },
  zh: {
    'Add channel models': '从渠道添加模型',
    'Per-minute averages in buckets of up to {{seconds}} seconds':
      '按最长 {{seconds}} 秒分段计算每分钟平均值',
    'Coverage is unknown; totals may be incomplete.':
      '统计覆盖范围未知，总计可能不完整。',
    'Totals include verified retained history; some older usage may be missing.':
      '总计包含已核实的留存历史，部分更早的用量可能缺失。',
    'Totals are partial and may not include all usage.':
      '当前总计为部分数据，可能未包含全部用量。',
    'Previous-period coverage is incomplete; comparisons may be affected.':
      '上一周期的统计覆盖不完整，比较结果可能受影响。',
    'No verified usage data available': '暂无已核实的用量数据',
    'Restore inheritance': '恢复继承',
    'Invalid key model mapping': '密钥模型映射无效',
    'Key mapping overrides the same source rule on the channel. Other rules inherit from the channel. Clear this list to restore inheritance.':
      '密钥映射会覆盖渠道中相同来源模型的规则，其他规则继承渠道配置。清空此列表可恢复继承。',
    'Deployment default': '部署默认值',
    'Leave blank to use the deployment default: environment setting, then build default, then {{repository}}.':
      '留空时使用部署默认值：依次采用环境设置、构建默认值，最后使用 {{repository}}。',
    'Load more': '加载更多',
    'Parsed numbers: {{count}}': '已解析 {{count}} 个数字',
    'Change prompts': '换一组提示词',
    'Fingerprint preview is unavailable. Change prompts and try again.':
      '指纹检测预览不可用，请换一组提示词后重试。',
    'Each prompt independently uses Chinese, English, Japanese, Korean, or French.':
      '每道提示词独立使用中文、英文、日文、韩文或法文。',
    'The upstream provider rejected the request.': '上游服务商拒绝了请求。',
    'The upstream provider reported a quota restriction.':
      '上游服务商报告了额度限制。',
    'The upstream provider is rate limiting requests.':
      '上游服务商正在限制请求频率。',
    'The upstream provider is temporarily unavailable.':
      '上游服务商暂时不可用。',
    'The upstream provider returned an error.': '上游服务商返回了错误。',
    'a fingerprint preview is required': '需要指纹检测预览。',
    'fingerprint preview is unavailable or expired':
      '指纹检测预览不可用或已过期。',
    'too many fingerprint previews; wait for one to expire':
      '指纹检测预览过多，请等待其中一个过期。',
    'authenticated fingerprint owner is unavailable':
      '无法获取指纹检测的已认证用户。',
    'invalid fingerprint key selection': '指纹检测的密钥选择无效。',
    'the selected key is unavailable for this model':
      '所选密钥无法用于此模型。',
    'fingerprint endpoint type is not supported': '不支持此指纹检测端点类型。',
    Postmortem: '事后分析',
    'No verified public status feed is available.':
      '暂无经过验证的公开状态数据源。',
    'The last successful fetch time is invalid.':
      '上次成功获取数据的时间无效。',
    'The official feed request timed out.': '官方数据源请求超时。',
    'The official feed hostname could not be resolved.':
      '无法解析官方数据源的主机名。',
    'The secure connection to the official feed failed.':
      '与官方数据源的安全连接失败。',
    'The connection to the official feed could not be completed.':
      '无法完成与官方数据源的连接。',
    'The official feed returned an HTTP error.': '官方数据源返回了 HTTP 错误。',
    'The official feed response could not be validated.':
      '无法验证官方数据源的响应。',
    'The official feed address is invalid.': '官方数据源地址无效。',
    'The official feed redirect was rejected.': '官方数据源的重定向被拒绝。',
    'The official feed response could not be read.':
      '无法读取官方数据源的响应。',
    'The official feed response exceeded the size limit.':
      '官方数据源的响应超过大小限制。',
    'Official feed data is unavailable.': '官方数据源的数据不可用。',
    'HTTP {{status}}': 'HTTP {{status}}',
    Fresh: '新近',
    'Status data': '状态数据',
    'Last known status': '最近已知状态',
    'No successful fetch yet.': '尚未成功获取数据。',
    Components: '服务组件',
    'Active incidents': '进行中的事件',
    'No active incidents reported.': '未报告进行中的事件。',
    'Active incident data is unavailable.': '进行中的事件数据不可用。',
    'Recent incidents': '近期事件',
    'Recent incident data is unavailable.': '近期事件数据不可用。',
    'No additional recent incidents reported.': '未报告其他近期事件。',
    'History last successful fetch': '历史记录上次成功获取时间',
    'History last checked': '历史记录上次检查时间',
    'Official feeds are cached for five minutes. Successful data older than thirty minutes is stale. Unverified feeds remain unavailable.':
      '官方数据源缓存五分钟。成功获取的数据超过三十分钟后视为过时。未经验证的数据源保持不可用。',
    'Everyone except me': '除我以外的所有人',
    'fingerprint request no longer matches the previewed prompt':
      '指纹检测请求与预览的提示词不再匹配。',
  },
  'zh-TW': {
    'Add channel models': '從渠道新增模型',
    'Per-minute averages in buckets of up to {{seconds}} seconds':
      '按最長 {{seconds}} 秒分段計算每分鐘平均值',
    'Coverage is unknown; totals may be incomplete.':
      '統計涵蓋範圍未知，總計可能不完整。',
    'Totals include verified retained history; some older usage may be missing.':
      '總計包含已核實的留存歷史，部分更早的用量可能缺失。',
    'Totals are partial and may not include all usage.':
      '目前總計為部分資料，可能未包含全部用量。',
    'Previous-period coverage is incomplete; comparisons may be affected.':
      '上一週期的統計涵蓋範圍不完整，比較結果可能受影響。',
    'No verified usage data available': '暫無已核實的用量資料',
    'Restore inheritance': '恢復繼承',
    'Invalid key model mapping': '金鑰模型對應無效',
    'Key mapping overrides the same source rule on the channel. Other rules inherit from the channel. Clear this list to restore inheritance.':
      '金鑰對應會覆寫通道中相同來源模型的規則，其他規則繼承通道設定。清除此清單可恢復繼承。',
    'Deployment default': '部署預設值',
    'Leave blank to use the deployment default: environment setting, then build default, then {{repository}}.':
      '留空時使用部署預設值：依序採用環境設定、建置預設值，最後使用 {{repository}}。',
    'Load more': '載入更多',
    'Parsed numbers: {{count}}': '已解析 {{count}} 個數字',
    'Change prompts': '換一組提示詞',
    'Fingerprint preview is unavailable. Change prompts and try again.':
      '指紋偵測預覽無法使用，請換一組提示詞後重試。',
    'Each prompt independently uses Chinese, English, Japanese, Korean, or French.':
      '每道提示詞獨立使用中文、英文、日文、韓文或法文。',
    'The upstream provider rejected the request.': '上游服務商拒絕了請求。',
    'The upstream provider reported a quota restriction.':
      '上游服務商回報了額度限制。',
    'The upstream provider is rate limiting requests.':
      '上游服務商正在限制請求頻率。',
    'The upstream provider is temporarily unavailable.':
      '上游服務商暫時無法使用。',
    'The upstream provider returned an error.': '上游服務商回傳了錯誤。',
    'a fingerprint preview is required': '需要指紋偵測預覽。',
    'fingerprint preview is unavailable or expired':
      '指紋偵測預覽無法使用或已過期。',
    'too many fingerprint previews; wait for one to expire':
      '指紋偵測預覽過多，請等待其中一個過期。',
    'authenticated fingerprint owner is unavailable':
      '無法取得指紋偵測的已驗證使用者。',
    'invalid fingerprint key selection': '指紋偵測的金鑰選擇無效。',
    'the selected key is unavailable for this model':
      '所選金鑰無法用於此模型。',
    'fingerprint endpoint type is not supported': '不支援此指紋偵測端點類型。',
    Postmortem: '事後分析',
    'No verified public status feed is available.':
      '目前沒有經過驗證的公開狀態資料來源。',
    'The last successful fetch time is invalid.':
      '上次成功取得資料的時間無效。',
    'The official feed request timed out.': '官方資料來源請求逾時。',
    'The official feed hostname could not be resolved.':
      '無法解析官方資料來源的主機名稱。',
    'The secure connection to the official feed failed.':
      '與官方資料來源的安全連線失敗。',
    'The connection to the official feed could not be completed.':
      '無法完成與官方資料來源的連線。',
    'The official feed returned an HTTP error.':
      '官方資料來源回傳了 HTTP 錯誤。',
    'The official feed response could not be validated.':
      '無法驗證官方資料來源的回應。',
    'The official feed address is invalid.': '官方資料來源位址無效。',
    'The official feed redirect was rejected.': '官方資料來源的重新導向遭拒。',
    'The official feed response could not be read.':
      '無法讀取官方資料來源的回應。',
    'The official feed response exceeded the size limit.':
      '官方資料來源的回應超過大小限制。',
    'Official feed data is unavailable.': '官方資料來源的資料無法使用。',
    'HTTP {{status}}': 'HTTP {{status}}',
    Fresh: '新近',
    'Status data': '狀態資料',
    'Last known status': '最近已知狀態',
    'No successful fetch yet.': '尚未成功取得資料。',
    Components: '服務元件',
    'Active incidents': '進行中的事件',
    'No active incidents reported.': '未回報進行中的事件。',
    'Active incident data is unavailable.': '進行中的事件資料無法使用。',
    'Recent incidents': '近期事件',
    'Recent incident data is unavailable.': '近期事件資料無法使用。',
    'No additional recent incidents reported.': '未回報其他近期事件。',
    'History last successful fetch': '歷史紀錄上次成功取得時間',
    'History last checked': '歷史紀錄上次檢查時間',
    'Official feeds are cached for five minutes. Successful data older than thirty minutes is stale. Unverified feeds remain unavailable.':
      '官方資料來源快取五分鐘。成功取得的資料超過三十分鐘後視為過時。未經驗證的資料來源維持無法使用。',
    'Everyone except me': '除我以外的所有人',
    'fingerprint request no longer matches the previewed prompt':
      '指紋偵測請求與預覽的提示詞不再相符。',
  },
  fr: {
    'Add channel models': 'Ajouter les modèles du canal',
    'Per-minute averages in buckets of up to {{seconds}} seconds':
      'Moyennes par minute sur des intervalles de {{seconds}} secondes maximum',
    'Coverage is unknown; totals may be incomplete.':
      'La couverture est inconnue ; les totaux peuvent être incomplets.',
    'Totals include verified retained history; some older usage may be missing.':
      'Les totaux incluent les données conservées et vérifiées ; des usages plus anciens peuvent manquer.',
    'Totals are partial and may not include all usage.':
      'Les totaux sont partiels et peuvent ne pas inclure tous les usages.',
    'Previous-period coverage is incomplete; comparisons may be affected.':
      'La couverture de la période précédente est incomplète ; les comparaisons peuvent être affectées.',
    'No verified usage data available':
      'Aucune donnée d’utilisation vérifiée disponible',
    'Restore inheritance': 'Rétablir l’héritage',
    'Invalid key model mapping': 'Correspondance de modèles de la clé invalide',
    'Key mapping overrides the same source rule on the channel. Other rules inherit from the channel. Clear this list to restore inheritance.':
      'La correspondance de la clé remplace la règle du canal pour le même modèle source. Les autres règles sont héritées du canal. Videz cette liste pour rétablir l’héritage.',
    'Deployment default': 'Valeur du déploiement',
    'Leave blank to use the deployment default: environment setting, then build default, then {{repository}}.':
      'Laissez vide pour utiliser la valeur du déploiement : paramètre d’environnement, puis valeur de compilation, puis {{repository}}.',
    'Load more': 'Charger plus',
    'Parsed numbers: {{count}}': 'Nombres reconnus : {{count}}',
    'Change prompts': 'Changer les instructions',
    'Fingerprint preview is unavailable. Change prompts and try again.':
      'L’aperçu de détection est indisponible. Changez les instructions et réessayez.',
    'Each prompt independently uses Chinese, English, Japanese, Korean, or French.':
      'Chaque instruction utilise indépendamment le chinois, l’anglais, le japonais, le coréen ou le français.',
    'The upstream provider rejected the request.':
      'Le fournisseur en amont a rejeté la requête.',
    'The upstream provider reported a quota restriction.':
      'Le fournisseur en amont a signalé une restriction de quota.',
    'The upstream provider is rate limiting requests.':
      'Le fournisseur en amont limite la fréquence des requêtes.',
    'The upstream provider is temporarily unavailable.':
      'Le fournisseur en amont est temporairement indisponible.',
    'The upstream provider returned an error.':
      'Le fournisseur en amont a renvoyé une erreur.',
    'a fingerprint preview is required':
      'Un aperçu de détection d’empreinte est requis.',
    'fingerprint preview is unavailable or expired':
      'L’aperçu de détection d’empreinte est indisponible ou a expiré.',
    'too many fingerprint previews; wait for one to expire':
      'Trop d’aperçus de détection d’empreinte. Attendez que l’un d’eux expire.',
    'authenticated fingerprint owner is unavailable':
      'L’utilisateur authentifié associé à la détection est indisponible.',
    'invalid fingerprint key selection':
      'La clé sélectionnée pour la détection d’empreinte est invalide.',
    'the selected key is unavailable for this model':
      'La clé sélectionnée n’est pas disponible pour ce modèle.',
    'fingerprint endpoint type is not supported':
      'Ce type de point de terminaison de détection d’empreinte n’est pas pris en charge.',
    Postmortem: 'Analyse après incident',
    'No verified public status feed is available.':
      'Aucun flux public d’état vérifié n’est disponible.',
    'The last successful fetch time is invalid.':
      'L’heure de la dernière récupération réussie est invalide.',
    'The official feed request timed out.':
      'Le délai de la requête au flux officiel a expiré.',
    'The official feed hostname could not be resolved.':
      'Le nom d’hôte du flux officiel n’a pas pu être résolu.',
    'The secure connection to the official feed failed.':
      'La connexion sécurisée au flux officiel a échoué.',
    'The connection to the official feed could not be completed.':
      'La connexion au flux officiel n’a pas pu être établie.',
    'The official feed returned an HTTP error.':
      'Le flux officiel a renvoyé une erreur HTTP.',
    'The official feed response could not be validated.':
      'La réponse du flux officiel n’a pas pu être validée.',
    'The official feed address is invalid.':
      'L’adresse du flux officiel est invalide.',
    'The official feed redirect was rejected.':
      'La redirection du flux officiel a été refusée.',
    'The official feed response could not be read.':
      'La réponse du flux officiel n’a pas pu être lue.',
    'The official feed response exceeded the size limit.':
      'La réponse du flux officiel dépasse la taille limite.',
    'Official feed data is unavailable.':
      'Les données du flux officiel sont indisponibles.',
    'HTTP {{status}}': 'HTTP {{status}}',
    Fresh: 'Récentes',
    'Status data': 'Données d’état',
    'Last known status': 'Dernier état connu',
    'No successful fetch yet.': 'Aucune récupération réussie pour le moment.',
    Components: 'Composants',
    'Active incidents': 'Incidents en cours',
    'No active incidents reported.': 'Aucun incident en cours signalé.',
    'Active incident data is unavailable.':
      'Les données des incidents en cours sont indisponibles.',
    'Recent incidents': 'Incidents récents',
    'Recent incident data is unavailable.':
      'Les données des incidents récents sont indisponibles.',
    'No additional recent incidents reported.':
      'Aucun autre incident récent signalé.',
    'History last successful fetch':
      'Dernière récupération réussie de l’historique',
    'History last checked': 'Dernière vérification de l’historique',
    'Official feeds are cached for five minutes. Successful data older than thirty minutes is stale. Unverified feeds remain unavailable.':
      'Les flux officiels sont mis en cache pendant cinq minutes. Les données récupérées avec succès il y a plus de trente minutes sont périmées. Les flux non vérifiés restent indisponibles.',
    'Everyone except me': 'Tout le monde sauf moi',
    'fingerprint request no longer matches the previewed prompt':
      'La requête de détection d’empreinte ne correspond plus à l’instruction prévisualisée.',
  },
  ja: {
    'Add channel models': 'チャネルのモデルを追加',
    'Per-minute averages in buckets of up to {{seconds}} seconds':
      '最大 {{seconds}} 秒の区間ごとに算出した1分あたりの平均値',
    'Coverage is unknown; totals may be incomplete.':
      '集計対象の範囲が不明なため、合計が不完全な可能性があります。',
    'Totals include verified retained history; some older usage may be missing.':
      '合計には検証済みの保存履歴が含まれますが、それ以前の使用量が一部欠けている可能性があります。',
    'Totals are partial and may not include all usage.':
      '合計は一部のデータに基づいており、すべての使用量を含まない可能性があります。',
    'Previous-period coverage is incomplete; comparisons may be affected.':
      '前期間の集計対象が不完全なため、比較に影響する可能性があります。',
    'No verified usage data available': '検証済みの使用量データがありません',
    'Restore inheritance': '継承に戻す',
    'Invalid key model mapping': 'キーのモデルマッピングが無効です',
    'Key mapping overrides the same source rule on the channel. Other rules inherit from the channel. Clear this list to restore inheritance.':
      'キーのマッピングは、同じ元モデルに対するチャネルのルールを上書きします。他のルールはチャネルから継承されます。このリストを空にすると継承に戻ります。',
    'Deployment default': 'デプロイの既定値',
    'Leave blank to use the deployment default: environment setting, then build default, then {{repository}}.':
      '空欄の場合、環境設定、ビルド時の既定値、{{repository}} の順に適用します。',
    'Load more': 'さらに読み込む',
    'Parsed numbers: {{count}}': '解析済みの数値：{{count}} 個',
    'Change prompts': 'プロンプトを変更',
    'Fingerprint preview is unavailable. Change prompts and try again.':
      'フィンガープリント検出のプレビューを利用できません。プロンプトを変更して再試行してください。',
    'Each prompt independently uses Chinese, English, Japanese, Korean, or French.':
      '各プロンプトは個別に中国語、英語、日本語、韓国語、フランス語のいずれかを使用します。',
    'The upstream provider rejected the request.':
      '上流プロバイダーがリクエストを拒否しました。',
    'The upstream provider reported a quota restriction.':
      '上流プロバイダーからクォータ制限が報告されました。',
    'The upstream provider is rate limiting requests.':
      '上流プロバイダーがリクエストの頻度を制限しています。',
    'The upstream provider is temporarily unavailable.':
      '上流プロバイダーは一時的に利用できません。',
    'The upstream provider returned an error.':
      '上流プロバイダーがエラーを返しました。',
    'a fingerprint preview is required':
      'フィンガープリント検出のプレビューが必要です。',
    'fingerprint preview is unavailable or expired':
      'フィンガープリント検出のプレビューを利用できないか、有効期限が切れています。',
    'too many fingerprint previews; wait for one to expire':
      'フィンガープリント検出のプレビューが多すぎます。いずれかの有効期限が切れるまでお待ちください。',
    'authenticated fingerprint owner is unavailable':
      'フィンガープリント検出の認証済みユーザーを取得できません。',
    'invalid fingerprint key selection':
      'フィンガープリント検出のキー選択が無効です。',
    'the selected key is unavailable for this model':
      '選択したキーはこのモデルでは利用できません。',
    'fingerprint endpoint type is not supported':
      'このフィンガープリント検出のエンドポイント種別には対応していません。',
    Postmortem: '事後分析',
    'No verified public status feed is available.':
      '確認済みの公開ステータスフィードはありません。',
    'The last successful fetch time is invalid.':
      '最後に取得に成功した時刻が無効です。',
    'The official feed request timed out.':
      '公式フィードへのリクエストがタイムアウトしました。',
    'The official feed hostname could not be resolved.':
      '公式フィードのホスト名を解決できませんでした。',
    'The secure connection to the official feed failed.':
      '公式フィードへの安全な接続に失敗しました。',
    'The connection to the official feed could not be completed.':
      '公式フィードへの接続を完了できませんでした。',
    'The official feed returned an HTTP error.':
      '公式フィードが HTTP エラーを返しました。',
    'The official feed response could not be validated.':
      '公式フィードの応答を検証できませんでした。',
    'The official feed address is invalid.':
      '公式フィードのアドレスが無効です。',
    'The official feed redirect was rejected.':
      '公式フィードのリダイレクトが拒否されました。',
    'The official feed response could not be read.':
      '公式フィードの応答を読み取れませんでした。',
    'The official feed response exceeded the size limit.':
      '公式フィードの応答がサイズ制限を超えました。',
    'Official feed data is unavailable.':
      '公式フィードのデータを利用できません。',
    'HTTP {{status}}': 'HTTP {{status}}',
    Fresh: '新しい',
    'Status data': 'ステータスデータ',
    'Last known status': '最後に確認された状態',
    'No successful fetch yet.': 'まだデータの取得に成功していません。',
    Components: 'コンポーネント',
    'Active incidents': '対応中のインシデント',
    'No active incidents reported.':
      '対応中のインシデントは報告されていません。',
    'Active incident data is unavailable.':
      '対応中のインシデントのデータを利用できません。',
    'Recent incidents': '最近のインシデント',
    'Recent incident data is unavailable.':
      '最近のインシデントのデータを利用できません。',
    'No additional recent incidents reported.':
      'ほかに最近のインシデントは報告されていません。',
    'History last successful fetch': '履歴の最終取得成功日時',
    'History last checked': '履歴の最終確認日時',
    'Official feeds are cached for five minutes. Successful data older than thirty minutes is stale. Unverified feeds remain unavailable.':
      '公式フィードは5分間キャッシュされます。取得に成功してから30分を超えたデータは古いデータとして扱われます。未確認のフィードは利用できません。',
    'Everyone except me': '自分以外の全員',
    'fingerprint request no longer matches the previewed prompt':
      'フィンガープリント検出のリクエストがプレビューしたプロンプトと一致しなくなりました。',
  },
  ru: {
    'Add channel models': 'Добавить модели канала',
    'Per-minute averages in buckets of up to {{seconds}} seconds':
      'Средние значения в минуту за интервалы до {{seconds}} секунд',
    'Coverage is unknown; totals may be incomplete.':
      'Охват данных неизвестен; итоговые значения могут быть неполными.',
    'Totals include verified retained history; some older usage may be missing.':
      'Итоги включают проверенные сохранённые данные; часть более ранней истории использования может отсутствовать.',
    'Totals are partial and may not include all usage.':
      'Итоговые значения частичные и могут учитывать не всё использование.',
    'Previous-period coverage is incomplete; comparisons may be affected.':
      'Данные за предыдущий период неполные; это может повлиять на сравнение.',
    'No verified usage data available':
      'Нет проверенных данных об использовании',
    'Restore inheritance': 'Восстановить наследование',
    'Invalid key model mapping': 'Недопустимое сопоставление моделей ключа',
    'Key mapping overrides the same source rule on the channel. Other rules inherit from the channel. Clear this list to restore inheritance.':
      'Сопоставление ключа заменяет правило канала для той же исходной модели. Остальные правила наследуются от канала. Очистите список, чтобы восстановить наследование.',
    'Deployment default': 'По умолчанию для установки',
    'Leave blank to use the deployment default: environment setting, then build default, then {{repository}}.':
      'Оставьте пустым для значения по умолчанию: сначала настройка окружения, затем значение сборки, затем {{repository}}.',
    'Load more': 'Загрузить ещё',
    'Parsed numbers: {{count}}': 'Распознано чисел: {{count}}',
    'Change prompts': 'Сменить промпты',
    'Fingerprint preview is unavailable. Change prompts and try again.':
      'Предпросмотр проверки отпечатка недоступен. Смените промпты и повторите попытку.',
    'Each prompt independently uses Chinese, English, Japanese, Korean, or French.':
      'Каждый промпт независимо использует китайский, английский, японский, корейский или французский язык.',
    'The upstream provider rejected the request.':
      'Вышестоящий провайдер отклонил запрос.',
    'The upstream provider reported a quota restriction.':
      'Вышестоящий провайдер сообщил об ограничении квоты.',
    'The upstream provider is rate limiting requests.':
      'Вышестоящий провайдер ограничивает частоту запросов.',
    'The upstream provider is temporarily unavailable.':
      'Вышестоящий провайдер временно недоступен.',
    'The upstream provider returned an error.':
      'Вышестоящий провайдер вернул ошибку.',
    'a fingerprint preview is required':
      'Для проверки отпечатка требуется предпросмотр.',
    'fingerprint preview is unavailable or expired':
      'Предпросмотр проверки отпечатка недоступен или срок его действия истёк.',
    'too many fingerprint previews; wait for one to expire':
      'Слишком много предпросмотров проверки отпечатка. Дождитесь истечения одного из них.',
    'authenticated fingerprint owner is unavailable':
      'Аутентифицированный владелец проверки отпечатка недоступен.',
    'invalid fingerprint key selection':
      'Недопустимый выбор ключа для проверки отпечатка.',
    'the selected key is unavailable for this model':
      'Выбранный ключ недоступен для этой модели.',
    'fingerprint endpoint type is not supported':
      'Тип конечной точки проверки отпечатка не поддерживается.',
    Postmortem: 'Анализ инцидента',
    'No verified public status feed is available.':
      'Нет доступного проверенного публичного источника данных о состоянии.',
    'The last successful fetch time is invalid.':
      'Некорректное время последнего успешного получения данных.',
    'The official feed request timed out.':
      'Истекло время ожидания ответа официального источника.',
    'The official feed hostname could not be resolved.':
      'Не удалось разрешить имя хоста официального источника.',
    'The secure connection to the official feed failed.':
      'Не удалось установить защищённое соединение с официальным источником.',
    'The connection to the official feed could not be completed.':
      'Не удалось установить соединение с официальным источником.',
    'The official feed returned an HTTP error.':
      'Официальный источник вернул ошибку HTTP.',
    'The official feed response could not be validated.':
      'Не удалось проверить ответ официального источника.',
    'The official feed address is invalid.':
      'Некорректный адрес официального источника.',
    'The official feed redirect was rejected.':
      'Перенаправление официального источника отклонено.',
    'The official feed response could not be read.':
      'Не удалось прочитать ответ официального источника.',
    'The official feed response exceeded the size limit.':
      'Ответ официального источника превысил ограничение размера.',
    'Official feed data is unavailable.':
      'Данные официального источника недоступны.',
    'HTTP {{status}}': 'HTTP {{status}}',
    Fresh: 'Свежие',
    'Status data': 'Данные о состоянии',
    'Last known status': 'Последнее известное состояние',
    'No successful fetch yet.': 'Данные ещё не удалось получить.',
    Components: 'Компоненты',
    'Active incidents': 'Текущие инциденты',
    'No active incidents reported.': 'О текущих инцидентах не сообщается.',
    'Active incident data is unavailable.':
      'Данные о текущих инцидентах недоступны.',
    'Recent incidents': 'Недавние инциденты',
    'Recent incident data is unavailable.':
      'Данные о недавних инцидентах недоступны.',
    'No additional recent incidents reported.':
      'О других недавних инцидентах не сообщается.',
    'History last successful fetch': 'Последнее успешное получение истории',
    'History last checked': 'Последняя проверка истории',
    'Official feeds are cached for five minutes. Successful data older than thirty minutes is stale. Unverified feeds remain unavailable.':
      'Официальные источники кэшируются на пять минут. Успешно полученные данные старше тридцати минут считаются устаревшими. Непроверенные источники остаются недоступными.',
    'Everyone except me': 'Все, кроме меня',
    'fingerprint request no longer matches the previewed prompt':
      'Запрос проверки отпечатка больше не соответствует промпту из предпросмотра.',
  },
  vi: {
    'Add channel models': 'Thêm mô hình của kênh',
    'Per-minute averages in buckets of up to {{seconds}} seconds':
      'Giá trị trung bình mỗi phút theo các khoảng tối đa {{seconds}} giây',
    'Coverage is unknown; totals may be incomplete.':
      'Chưa rõ phạm vi dữ liệu; tổng số có thể chưa đầy đủ.',
    'Totals include verified retained history; some older usage may be missing.':
      'Tổng số gồm lịch sử còn lưu đã được xác minh; có thể thiếu một phần mức sử dụng cũ hơn.',
    'Totals are partial and may not include all usage.':
      'Tổng số chỉ phản ánh một phần dữ liệu và có thể chưa bao gồm toàn bộ mức sử dụng.',
    'Previous-period coverage is incomplete; comparisons may be affected.':
      'Dữ liệu của kỳ trước chưa đầy đủ; kết quả so sánh có thể bị ảnh hưởng.',
    'No verified usage data available':
      'Chưa có dữ liệu sử dụng đã được xác minh',
    'Restore inheritance': 'Khôi phục kế thừa',
    'Invalid key model mapping': 'Ánh xạ mô hình của khóa không hợp lệ',
    'Key mapping overrides the same source rule on the channel. Other rules inherit from the channel. Clear this list to restore inheritance.':
      'Ánh xạ của khóa ghi đè quy tắc của kênh cho cùng mô hình nguồn. Các quy tắc khác được kế thừa từ kênh. Xóa danh sách này để khôi phục kế thừa.',
    'Deployment default': 'Mặc định của bản triển khai',
    'Leave blank to use the deployment default: environment setting, then build default, then {{repository}}.':
      'Để trống để dùng mặc định của bản triển khai: thiết lập môi trường, rồi mặc định khi biên dịch, cuối cùng là {{repository}}.',
    'Load more': 'Tải thêm',
    'Parsed numbers: {{count}}': 'Số đã phân tích: {{count}}',
    'Change prompts': 'Đổi bộ câu lệnh',
    'Fingerprint preview is unavailable. Change prompts and try again.':
      'Không thể xem trước phép kiểm tra dấu vân tay. Hãy đổi bộ câu lệnh rồi thử lại.',
    'Each prompt independently uses Chinese, English, Japanese, Korean, or French.':
      'Mỗi câu lệnh dùng độc lập một trong các ngôn ngữ: Trung, Anh, Nhật, Hàn hoặc Pháp.',
    'The upstream provider rejected the request.':
      'Nhà cung cấp thượng nguồn đã từ chối yêu cầu.',
    'The upstream provider reported a quota restriction.':
      'Nhà cung cấp thượng nguồn báo có giới hạn hạn mức.',
    'The upstream provider is rate limiting requests.':
      'Nhà cung cấp thượng nguồn đang giới hạn tần suất yêu cầu.',
    'The upstream provider is temporarily unavailable.':
      'Nhà cung cấp thượng nguồn tạm thời không khả dụng.',
    'The upstream provider returned an error.':
      'Nhà cung cấp thượng nguồn đã trả về lỗi.',
    'a fingerprint preview is required':
      'Cần có bản xem trước kiểm tra dấu vân tay.',
    'fingerprint preview is unavailable or expired':
      'Bản xem trước kiểm tra dấu vân tay không khả dụng hoặc đã hết hạn.',
    'too many fingerprint previews; wait for one to expire':
      'Có quá nhiều bản xem trước kiểm tra dấu vân tay. Hãy chờ một bản hết hạn.',
    'authenticated fingerprint owner is unavailable':
      'Chủ sở hữu đã xác thực của phép kiểm tra dấu vân tay không khả dụng.',
    'invalid fingerprint key selection':
      'Lựa chọn khóa cho phép kiểm tra dấu vân tay không hợp lệ.',
    'the selected key is unavailable for this model':
      'Khóa đã chọn không dùng được cho mô hình này.',
    'fingerprint endpoint type is not supported':
      'Loại điểm cuối kiểm tra dấu vân tay không được hỗ trợ.',
    Postmortem: 'Phân tích sau sự cố',
    'No verified public status feed is available.':
      'Không có nguồn dữ liệu trạng thái công khai đã được xác minh.',
    'The last successful fetch time is invalid.':
      'Thời điểm lấy dữ liệu thành công gần nhất không hợp lệ.',
    'The official feed request timed out.':
      'Yêu cầu tới nguồn dữ liệu chính thức đã hết thời gian chờ.',
    'The official feed hostname could not be resolved.':
      'Không thể phân giải tên máy chủ của nguồn dữ liệu chính thức.',
    'The secure connection to the official feed failed.':
      'Kết nối bảo mật tới nguồn dữ liệu chính thức thất bại.',
    'The connection to the official feed could not be completed.':
      'Không thể hoàn tất kết nối tới nguồn dữ liệu chính thức.',
    'The official feed returned an HTTP error.':
      'Nguồn dữ liệu chính thức trả về lỗi HTTP.',
    'The official feed response could not be validated.':
      'Không thể xác thực phản hồi từ nguồn dữ liệu chính thức.',
    'The official feed address is invalid.':
      'Địa chỉ nguồn dữ liệu chính thức không hợp lệ.',
    'The official feed redirect was rejected.':
      'Chuyển hướng của nguồn dữ liệu chính thức đã bị từ chối.',
    'The official feed response could not be read.':
      'Không thể đọc phản hồi từ nguồn dữ liệu chính thức.',
    'The official feed response exceeded the size limit.':
      'Phản hồi từ nguồn dữ liệu chính thức vượt quá giới hạn kích thước.',
    'Official feed data is unavailable.':
      'Dữ liệu từ nguồn chính thức không khả dụng.',
    'HTTP {{status}}': 'HTTP {{status}}',
    Fresh: 'Còn mới',
    'Status data': 'Dữ liệu trạng thái',
    'Last known status': 'Trạng thái ghi nhận gần nhất',
    'No successful fetch yet.': 'Chưa lấy dữ liệu thành công lần nào.',
    Components: 'Thành phần',
    'Active incidents': 'Sự cố đang diễn ra',
    'No active incidents reported.': 'Không có báo cáo về sự cố đang diễn ra.',
    'Active incident data is unavailable.':
      'Dữ liệu sự cố đang diễn ra không khả dụng.',
    'Recent incidents': 'Sự cố gần đây',
    'Recent incident data is unavailable.':
      'Dữ liệu sự cố gần đây không khả dụng.',
    'No additional recent incidents reported.':
      'Không có báo cáo về sự cố gần đây nào khác.',
    'History last successful fetch': 'Lần lấy lịch sử thành công gần nhất',
    'History last checked': 'Lần kiểm tra lịch sử gần nhất',
    'Official feeds are cached for five minutes. Successful data older than thirty minutes is stale. Unverified feeds remain unavailable.':
      'Nguồn dữ liệu chính thức được lưu đệm trong năm phút. Dữ liệu được lấy thành công cách đây hơn ba mươi phút được coi là cũ. Các nguồn chưa được xác minh vẫn không khả dụng.',
    'Everyone except me': 'Mọi người trừ tôi',
    'fingerprint request no longer matches the previewed prompt':
      'Yêu cầu kiểm tra dấu vân tay không còn khớp với câu lệnh đã xem trước.',
  },
}

const responseControlsTranslations = {
  en: {
    'All channel models': 'All channel models',
    'Add to key': 'Add to key',
    'Add all': 'Add all',
    'View models for Key {{id}}': 'View models for Key {{id}}',
    'Success rate: High to Low': 'Success rate: High to Low',
    'Success rate: Low to High': 'Success rate: Low to High',
    'Upstream error responses': 'Upstream error responses',
    'Customize filtered error messages without changing the upstream HTTP status.':
      'Customize filtered error messages without changing the upstream HTTP status.',
    'Built-in defaults follow the client language. Custom messages use the exact text saved.':
      'Built-in defaults follow the client language. Custom messages use the exact text saved.',
    'Restore defaults changes the draft. Save Changes applies it.':
      'Restore defaults changes the draft. Save Changes applies it.',
    'Message for {{category}}': 'Message for {{category}}',
    'Use at most 1024 characters for each error message.':
      'Use at most 1024 characters for each error message.',
    'Failed to save upstream error messages. Your draft is unchanged.':
      'Failed to save upstream error messages. Your draft is unchanged.',
    'Timed out waiting for the first upstream response body byte.':
      'Timed out waiting for the first upstream response body byte.',
    'Normal reply filtering': 'Normal reply filtering',
    'Use Check replies and Rejection message in request-filter. request-redact masks matched reply text with ***.':
      'Use Check replies and Rejection message in request-filter. request-redact masks matched reply text with ***.',
    'Preview {{category}}': 'Preview {{category}}',
    'Upstream error preview': 'Upstream error preview',
    'This example uses HTTP 429. The actual upstream status is preserved.':
      'This example uses HTTP 429. The actual upstream status is preserved.',
    'JSON example': 'JSON example',
    'SSE example': 'SSE example',
    'WebSocket example': 'WebSocket example',
    'For streams and WebSockets, headers already sent stay unchanged.':
      'For streams and WebSockets, headers already sent stay unchanged.',
    'No upstream response': 'No upstream response',
    'Upstream HTTP status': 'Upstream HTTP status',
    'Response details': 'Response details',
    'Sanitized response body': 'Sanitized response body',
    'Response body is empty': 'Response body is empty',
    'Response details were truncated': 'Response details were truncated',
  },
  zh: {
    'All channel models': '全部渠道模型',
    'Add to key': '添加到密钥',
    'Add all': '全部添加',
    'View models for Key {{id}}': '查看密钥 {{id}} 的模型',
    'Success rate: High to Low': '成功率：从高到低',
    'Success rate: Low to High': '成功率：从低到高',
    'Upstream error responses': '上游错误响应',
    'Customize filtered error messages without changing the upstream HTTP status.':
      '自定义筛选后的错误消息，不更改上游 HTTP 状态码。',
    'Built-in defaults follow the client language. Custom messages use the exact text saved.':
      '内置默认消息使用客户端语言。自定义消息使用保存的原文。',
    'Restore defaults changes the draft. Save Changes applies it.':
      '恢复默认值只会修改草稿。点击“保存更改”后才会应用。',
    'Message for {{category}}': '{{category}} 的消息',
    'Use at most 1024 characters for each error message.':
      '每条错误消息最多可输入 1024 个字符。',
    'Failed to save upstream error messages. Your draft is unchanged.':
      '上游错误消息保存失败，草稿保持不变。',
    'Timed out waiting for the first upstream response body byte.':
      '等待上游响应正文的首个字节超时。',
    'Normal reply filtering': '普通回复筛选',
    'Use Check replies and Rejection message in request-filter. request-redact masks matched reply text with ***.':
      '在 request-filter 中使用“检查回复”和“拒绝消息”。request-redact 会将匹配的回复文本替换为 ***。',
    'Preview {{category}}': '预览 {{category}}',
    'Upstream error preview': '上游错误预览',
    'This example uses HTTP 429. The actual upstream status is preserved.':
      '此示例使用 HTTP 429。实际的上游状态码会保留。',
    'JSON example': 'JSON 示例',
    'SSE example': 'SSE 示例',
    'WebSocket example': 'WebSocket 示例',
    'For streams and WebSockets, headers already sent stay unchanged.':
      '对于流式响应和 WebSocket，已发送的标头保持不变。',
    'No upstream response': '没有上游响应',
    'Upstream HTTP status': '上游 HTTP 状态码',
    'Response details': '响应详情',
    'Sanitized response body': '已清理的响应正文',
    'Response body is empty': '响应正文为空',
    'Response details were truncated': '响应详情已截断',
  },
  'zh-TW': {
    'All channel models': '所有渠道模型',
    'Add to key': '新增至金鑰',
    'Add all': '全部新增',
    'View models for Key {{id}}': '檢視金鑰 {{id}} 的模型',
    'Success rate: High to Low': '成功率：由高至低',
    'Success rate: Low to High': '成功率：由低至高',
    'Upstream error responses': '上游錯誤回應',
    'Customize filtered error messages without changing the upstream HTTP status.':
      '自訂篩選後的錯誤訊息，不變更上游 HTTP 狀態碼。',
    'Built-in defaults follow the client language. Custom messages use the exact text saved.':
      '內建預設訊息會依照用戶端語言顯示。自訂訊息會使用儲存的原文。',
    'Restore defaults changes the draft. Save Changes applies it.':
      '還原預設值只會變更草稿。按下「儲存變更」後才會套用。',
    'Message for {{category}}': '{{category}} 的訊息',
    'Use at most 1024 characters for each error message.':
      '每則錯誤訊息最多可輸入 1024 個字元。',
    'Failed to save upstream error messages. Your draft is unchanged.':
      '上游錯誤訊息儲存失敗，草稿維持不變。',
    'Timed out waiting for the first upstream response body byte.':
      '等待上游回應本文的首個位元組逾時。',
    'Normal reply filtering': '一般回覆篩選',
    'Use Check replies and Rejection message in request-filter. request-redact masks matched reply text with ***.':
      '在 request-filter 中使用「檢查回覆」和「拒絕訊息」。request-redact 會將符合的回覆文字遮罩為 ***。',
    'Preview {{category}}': '預覽 {{category}}',
    'Upstream error preview': '上游錯誤預覽',
    'This example uses HTTP 429. The actual upstream status is preserved.':
      '此範例使用 HTTP 429。實際的上游狀態碼會保留。',
    'JSON example': 'JSON 範例',
    'SSE example': 'SSE 範例',
    'WebSocket example': 'WebSocket 範例',
    'For streams and WebSockets, headers already sent stay unchanged.':
      '對於串流和 WebSocket，已傳送的標頭維持不變。',
    'No upstream response': '沒有上游回應',
    'Upstream HTTP status': '上游 HTTP 狀態碼',
    'Response details': '回應詳細資料',
    'Sanitized response body': '已清理的回應本文',
    'Response body is empty': '回應本文為空',
    'Response details were truncated': '回應詳細資料已截斷',
  },
  fr: {
    'All channel models': 'Tous les modèles du canal',
    'Add to key': 'Ajouter à la clé',
    'Add all': 'Tout ajouter',
    'View models for Key {{id}}': 'Voir les modèles de la clé {{id}}',
    'Success rate: High to Low':
      'Taux de réussite : du plus élevé au plus faible',
    'Success rate: Low to High':
      'Taux de réussite : du plus faible au plus élevé',
    'Upstream error responses': 'Erreurs du fournisseur en amont',
    'Customize filtered error messages without changing the upstream HTTP status.':
      'Personnalisez les messages d’erreur filtrés sans modifier le statut HTTP en amont.',
    'Built-in defaults follow the client language. Custom messages use the exact text saved.':
      'Les valeurs par défaut suivent la langue du client. Les messages personnalisés reprennent le texte enregistré.',
    'Restore defaults changes the draft. Save Changes applies it.':
      'Le rétablissement des valeurs par défaut modifie le brouillon. Enregistrez pour l’appliquer.',
    'Message for {{category}}': 'Message pour {{category}}',
    'Use at most 1024 characters for each error message.':
      'Chaque message d’erreur est limité à 1 024 caractères.',
    'Failed to save upstream error messages. Your draft is unchanged.':
      'Échec de l’enregistrement des messages d’erreur en amont. Le brouillon est inchangé.',
    'Timed out waiting for the first upstream response body byte.':
      'Le délai d’attente du premier octet du corps de réponse en amont a expiré.',
    'Normal reply filtering': 'Filtrage des réponses normales',
    'Use Check replies and Rejection message in request-filter. request-redact masks matched reply text with ***.':
      'Utilisez « Vérifier les réponses » et « Message de refus » dans request-filter. request-redact masque les réponses correspondantes avec ***.',
    'Preview {{category}}': 'Aperçu de {{category}}',
    'Upstream error preview': 'Aperçu d’erreur en amont',
    'This example uses HTTP 429. The actual upstream status is preserved.':
      'Cet exemple utilise HTTP 429. Le statut réel en amont est conservé.',
    'JSON example': 'Exemple JSON',
    'SSE example': 'Exemple SSE',
    'WebSocket example': 'Exemple WebSocket',
    'For streams and WebSockets, headers already sent stay unchanged.':
      'Pour les flux et WebSockets, les en-têtes déjà envoyés restent inchangés.',
    'No upstream response': 'Aucune réponse en amont',
    'Upstream HTTP status': 'Statut HTTP en amont',
    'Response details': 'Détails de la réponse',
    'Sanitized response body': 'Corps de réponse assaini',
    'Response body is empty': 'Le corps de la réponse est vide',
    'Response details were truncated':
      'Les détails de la réponse ont été tronqués',
  },
  ja: {
    'All channel models': 'すべてのチャネルモデル',
    'Add to key': 'キーに追加',
    'Add all': 'すべて追加',
    'View models for Key {{id}}': 'キー {{id}} のモデルを表示',
    'Success rate: High to Low': '成功率：高い順',
    'Success rate: Low to High': '成功率：低い順',
    'Upstream error responses': '上流エラー応答',
    'Customize filtered error messages without changing the upstream HTTP status.':
      '上流の HTTP ステータスを変更せずに、フィルター後のエラーメッセージをカスタマイズします。',
    'Built-in defaults follow the client language. Custom messages use the exact text saved.':
      '組み込みの既定メッセージはクライアントの言語に従います。カスタムメッセージには保存したテキストがそのまま使われます。',
    'Restore defaults changes the draft. Save Changes applies it.':
      '既定値に戻すと下書きが変更されます。「変更を保存」を押すと適用されます。',
    'Message for {{category}}': '{{category}} のメッセージ',
    'Use at most 1024 characters for each error message.':
      '各エラーメッセージは 1024 文字以内で入力してください。',
    'Failed to save upstream error messages. Your draft is unchanged.':
      '上流エラーメッセージを保存できませんでした。下書きは変更されていません。',
    'Timed out waiting for the first upstream response body byte.':
      '上流応答本文の最初のバイトを待機中にタイムアウトしました。',
    'Normal reply filtering': '通常の返信フィルター',
    'Use Check replies and Rejection message in request-filter. request-redact masks matched reply text with ***.':
      'request-filter の「返信を確認」と「拒否メッセージ」を使用します。request-redact は一致した返信テキストを *** に置き換えます。',
    'Preview {{category}}': '{{category}} をプレビュー',
    'Upstream error preview': '上流エラーのプレビュー',
    'This example uses HTTP 429. The actual upstream status is preserved.':
      'この例では HTTP 429 を使用します。実際の上流ステータスは保持されます。',
    'JSON example': 'JSON の例',
    'SSE example': 'SSE の例',
    'WebSocket example': 'WebSocket の例',
    'For streams and WebSockets, headers already sent stay unchanged.':
      'ストリームと WebSocket では、送信済みのヘッダーは変更されません。',
    'No upstream response': '上流応答なし',
    'Upstream HTTP status': '上流 HTTP ステータス',
    'Response details': '応答の詳細',
    'Sanitized response body': 'サニタイズ済み応答本文',
    'Response body is empty': '応答本文は空です',
    'Response details were truncated': '応答の詳細は省略されています',
  },
  ru: {
    'All channel models': 'Все модели канала',
    'Add to key': 'Добавить к ключу',
    'Add all': 'Добавить все',
    'View models for Key {{id}}': 'Показать модели ключа {{id}}',
    'Success rate: High to Low': 'Успешность: от высокой к низкой',
    'Success rate: Low to High': 'Успешность: от низкой к высокой',
    'Upstream error responses': 'Ошибки провайдера',
    'Customize filtered error messages without changing the upstream HTTP status.':
      'Настройте отфильтрованные сообщения об ошибках, не меняя HTTP-статус провайдера.',
    'Built-in defaults follow the client language. Custom messages use the exact text saved.':
      'Встроенные значения по умолчанию соответствуют языку клиента. Для пользовательских сообщений используется сохранённый текст.',
    'Restore defaults changes the draft. Save Changes applies it.':
      'Восстановление значений по умолчанию меняет черновик. Нажмите «Сохранить изменения», чтобы применить его.',
    'Message for {{category}}': 'Сообщение для {{category}}',
    'Use at most 1024 characters for each error message.':
      'Длина каждого сообщения об ошибке не должна превышать 1024 символа.',
    'Failed to save upstream error messages. Your draft is unchanged.':
      'Не удалось сохранить сообщения об ошибках провайдера. Черновик не изменён.',
    'Timed out waiting for the first upstream response body byte.':
      'Истекло время ожидания первого байта тела ответа провайдера.',
    'Normal reply filtering': 'Фильтрация обычных ответов',
    'Use Check replies and Rejection message in request-filter. request-redact masks matched reply text with ***.':
      'Используйте параметры «Проверять ответы» и «Сообщение об отклонении» в request-filter. request-redact заменяет совпавший текст ответа на ***.',
    'Preview {{category}}': 'Предпросмотр: {{category}}',
    'Upstream error preview': 'Предпросмотр ошибки провайдера',
    'This example uses HTTP 429. The actual upstream status is preserved.':
      'В примере используется HTTP 429. Фактический статус провайдера сохраняется.',
    'JSON example': 'Пример JSON',
    'SSE example': 'Пример SSE',
    'WebSocket example': 'Пример WebSocket',
    'For streams and WebSockets, headers already sent stay unchanged.':
      'Для потоков и WebSocket уже отправленные заголовки не меняются.',
    'No upstream response': 'Ответа провайдера нет',
    'Upstream HTTP status': 'HTTP-статус провайдера',
    'Response details': 'Подробности ответа',
    'Sanitized response body': 'Очищенное тело ответа',
    'Response body is empty': 'Тело ответа пустое',
    'Response details were truncated': 'Подробности ответа сокращены',
  },
  vi: {
    'All channel models': 'Tất cả mô hình của kênh',
    'Add to key': 'Thêm vào khóa',
    'Add all': 'Thêm tất cả',
    'View models for Key {{id}}': 'Xem mô hình của khóa {{id}}',
    'Success rate: High to Low': 'Tỷ lệ thành công: cao đến thấp',
    'Success rate: Low to High': 'Tỷ lệ thành công: thấp đến cao',
    'Upstream error responses': 'Lỗi từ nhà cung cấp thượng nguồn',
    'Customize filtered error messages without changing the upstream HTTP status.':
      'Tùy chỉnh thông báo lỗi đã lọc mà không thay đổi trạng thái HTTP thượng nguồn.',
    'Built-in defaults follow the client language. Custom messages use the exact text saved.':
      'Thông báo mặc định tích hợp sẵn theo ngôn ngữ của máy khách. Thông báo tùy chỉnh dùng đúng nội dung đã lưu.',
    'Restore defaults changes the draft. Save Changes applies it.':
      'Khôi phục mặc định sẽ thay đổi bản nháp. Chọn Lưu thay đổi để áp dụng.',
    'Message for {{category}}': 'Thông báo cho {{category}}',
    'Use at most 1024 characters for each error message.':
      'Mỗi thông báo lỗi tối đa 1024 ký tự.',
    'Failed to save upstream error messages. Your draft is unchanged.':
      'Không lưu được thông báo lỗi thượng nguồn. Bản nháp không thay đổi.',
    'Timed out waiting for the first upstream response body byte.':
      'Đã hết thời gian chờ byte đầu tiên trong nội dung phản hồi thượng nguồn.',
    'Normal reply filtering': 'Lọc phản hồi thông thường',
    'Use Check replies and Rejection message in request-filter. request-redact masks matched reply text with ***.':
      'Dùng Check replies và Rejection message trong request-filter. request-redact che nội dung phản hồi khớp bằng ***.',
    'Preview {{category}}': 'Xem trước {{category}}',
    'Upstream error preview': 'Xem trước lỗi thượng nguồn',
    'This example uses HTTP 429. The actual upstream status is preserved.':
      'Ví dụ này dùng HTTP 429. Trạng thái thượng nguồn thực tế được giữ nguyên.',
    'JSON example': 'Ví dụ JSON',
    'SSE example': 'Ví dụ SSE',
    'WebSocket example': 'Ví dụ WebSocket',
    'For streams and WebSockets, headers already sent stay unchanged.':
      'Với luồng và WebSocket, các tiêu đề đã gửi được giữ nguyên.',
    'No upstream response': 'Không có phản hồi thượng nguồn',
    'Upstream HTTP status': 'Trạng thái HTTP thượng nguồn',
    'Response details': 'Chi tiết phản hồi',
    'Sanitized response body': 'Nội dung phản hồi đã làm sạch',
    'Response body is empty': 'Nội dung phản hồi trống',
    'Response details were truncated': 'Chi tiết phản hồi đã bị cắt bớt',
  },
}

for (const [locale, translations] of Object.entries(
  responseControlsTranslations
)) {
  Object.assign(newKeys[locale], translations)
}

const channelTranslations = {
  en: {
    'Base URL pool': 'Base URL pool',
    'One HTTP(S) URL per line, up to 16 unique addresses. Paths are preserved; credentials, query and fragment are not allowed. Empty uses Base URL or the provider default.':
      'One HTTP(S) URL per line, up to 16 unique addresses. Paths are preserved; credentials, query and fragment are not allowed. Empty uses Base URL or the provider default.',
    'Optional HTTP(S) navigation address. Query and fragment are allowed. Empty opens the first effective Base URL.':
      'Optional HTTP(S) navigation address. Query and fragment are allowed. Empty opens the first effective Base URL.',
    'Base URL pool must contain at most 16 URLs':
      'Base URL pool must contain at most 16 URLs',
    'Base URL pool must not contain duplicate URLs':
      'Base URL pool must not contain duplicate URLs',
    'Base URLs must be HTTP(S), at most 2048 bytes, without credentials, query, fragment, control characters or backslashes':
      'Base URLs must be HTTP(S), at most 2048 bytes, without credentials, query, fragment, control characters or backslashes',
    'Homepage URL must be HTTP(S), at most 2048 bytes, without credentials, control characters or backslashes':
      'Homepage URL must be HTTP(S), at most 2048 bytes, without credentials, control characters or backslashes',
    'Upstream address settings are only supported for OpenAI and Anthropic channels':
      'Upstream address settings are only supported for OpenAI and Anthropic channels',
    'Upstream protocol': 'Upstream protocol',
    'Upstream protocol for Key {{id}}': 'Upstream protocol for Key {{id}}',
    'This channel does not support a compatible upstream endpoint for this request':
      'This channel does not support a compatible upstream endpoint for this request',
    '{{done}} of {{total}} challenges processed':
      '{{done}} of {{total}} challenges processed',
    'fingerprint request failed (HTTP {{status}})':
      'fingerprint request failed (HTTP {{status}})',
    'fingerprint request could not be completed':
      'fingerprint request could not be completed',
    'fingerprint reference data is not available':
      'fingerprint reference data is not available',
    'the reply contained no text to score':
      'the reply contained no text to score',
    'fingerprint check was not found or has expired':
      'fingerprint check was not found or has expired',
    'fingerprint check already finished': 'fingerprint check already finished',
    'too many fingerprint checks are running; wait for one to finish':
      'too many fingerprint checks are running; wait for one to finish',
    'fingerprint sample cannot be retried':
      'fingerprint sample cannot be retried',
    'fingerprint retry budget is exhausted':
      'fingerprint retry budget is exhausted',
    'a model is required': 'a model is required',
    'invalid channel id': 'invalid channel id',
    'the challenge count must be between 1 and 3':
      'the challenge count must be between 1 and 3',
    'Waiting for reply: {{seconds}}s elapsed; request timeout {{timeout}}s.':
      'Waiting for reply: {{seconds}}s elapsed; request timeout {{timeout}}s.',
    'Retries only this failed sample using the same prompt. This sends one additional paid request within the remaining run budget.':
      'Retries only this failed sample using the same prompt. This sends one additional paid request within the remaining run budget.',
    'Retry sample': 'Retry sample',
  },
  zh: {
    'Base URL pool': '基础 URL 池',
    'One HTTP(S) URL per line, up to 16 unique addresses. Paths are preserved; credentials, query and fragment are not allowed. Empty uses Base URL or the provider default.':
      '每行一个 HTTP(S) URL，最多 16 个不重复地址。保留路径，不允许包含凭据、查询参数或片段。留空时使用基础 URL 或供应商默认地址。',
    'Optional HTTP(S) navigation address. Query and fragment are allowed. Empty opens the first effective Base URL.':
      '可选的 HTTP(S) 跳转地址，允许查询参数和片段。留空时打开第一个有效基础 URL。',
    'Base URL pool must contain at most 16 URLs':
      '基础 URL 池最多包含 16 个 URL',
    'Base URL pool must not contain duplicate URLs':
      '基础 URL 池不能包含重复 URL',
    'Base URLs must be HTTP(S), at most 2048 bytes, without credentials, query, fragment, control characters or backslashes':
      '基础 URL 必须使用 HTTP(S)，不超过 2048 字节，且不能包含凭据、查询参数、片段、控制字符或反斜杠',
    'Homepage URL must be HTTP(S), at most 2048 bytes, without credentials, control characters or backslashes':
      '主页 URL 必须使用 HTTP(S)，不超过 2048 字节，且不能包含凭据、控制字符或反斜杠',
    'Upstream address settings are only supported for OpenAI and Anthropic channels':
      '仅 OpenAI 和 Anthropic 渠道支持上游地址设置',
    'Upstream protocol': '上游协议',
    'Upstream protocol for Key {{id}}': '密钥 {{id}} 的上游协议',
    'This channel does not support a compatible upstream endpoint for this request':
      '此渠道不支持与该请求兼容的上游端点',
    '{{done}} of {{total}} challenges processed':
      '已处理 {{done}} / {{total}} 个挑战',
    'fingerprint request failed (HTTP {{status}})':
      '指纹请求失败（HTTP {{status}}）',
    'fingerprint request could not be completed': '指纹请求无法完成',
    'fingerprint reference data is not available': '指纹参考数据不可用',
    'the reply contained no text to score': '回复中没有可评分的文本',
    'fingerprint check was not found or has expired': '指纹检测不存在或已过期',
    'fingerprint check already finished': '指纹检测已结束',
    'too many fingerprint checks are running; wait for one to finish':
      '运行中的指纹检测过多，请等待其中一个结束',
    'fingerprint sample cannot be retried': '此指纹样本无法重试',
    'fingerprint retry budget is exhausted': '指纹重试预算已耗尽',
    'a model is required': '必须选择模型',
    'invalid channel id': '渠道 ID 无效',
    'the challenge count must be between 1 and 3':
      '挑战数量必须介于 1 和 3 之间',
    'Waiting for reply: {{seconds}}s elapsed; request timeout {{timeout}}s.':
      '等待回复：已用 {{seconds}} 秒，请求超时为 {{timeout}} 秒。',
    'Retries only this failed sample using the same prompt. This sends one additional paid request within the remaining run budget.':
      '仅使用相同提示词重试此失败样本。这会在剩余运行预算内额外发送一次付费请求。',
    'Retry sample': '重试样本',
  },
  'zh-TW': {
    'Base URL pool': '基礎 URL 集區',
    'One HTTP(S) URL per line, up to 16 unique addresses. Paths are preserved; credentials, query and fragment are not allowed. Empty uses Base URL or the provider default.':
      '每行一個 HTTP(S) URL，最多 16 個不重複位址。保留路徑，不允許包含憑證、查詢參數或片段。留空時使用基礎 URL 或供應商預設位址。',
    'Optional HTTP(S) navigation address. Query and fragment are allowed. Empty opens the first effective Base URL.':
      '選填的 HTTP(S) 導覽位址，允許查詢參數和片段。留空時開啟第一個有效基礎 URL。',
    'Base URL pool must contain at most 16 URLs':
      '基礎 URL 集區最多包含 16 個 URL',
    'Base URL pool must not contain duplicate URLs':
      '基礎 URL 集區不能包含重複 URL',
    'Base URLs must be HTTP(S), at most 2048 bytes, without credentials, query, fragment, control characters or backslashes':
      '基礎 URL 必須使用 HTTP(S)，不超過 2048 位元組，且不能包含憑證、查詢參數、片段、控制字元或反斜線',
    'Homepage URL must be HTTP(S), at most 2048 bytes, without credentials, control characters or backslashes':
      '首頁 URL 必須使用 HTTP(S)，不超過 2048 位元組，且不能包含憑證、控制字元或反斜線',
    'Upstream address settings are only supported for OpenAI and Anthropic channels':
      '僅 OpenAI 和 Anthropic 渠道支援上游位址設定',
    'Upstream protocol': '上游協定',
    'Upstream protocol for Key {{id}}': '金鑰 {{id}} 的上游協定',
    'This channel does not support a compatible upstream endpoint for this request':
      '此渠道不支援與此請求相容的上游端點',
    '{{done}} of {{total}} challenges processed':
      '已處理 {{done}} / {{total}} 個挑戰',
    'fingerprint request failed (HTTP {{status}})':
      '指紋請求失敗（HTTP {{status}}）',
    'fingerprint request could not be completed': '指紋請求無法完成',
    'fingerprint reference data is not available': '指紋參考資料無法使用',
    'the reply contained no text to score': '回覆中沒有可評分的文字',
    'fingerprint check was not found or has expired': '指紋檢測不存在或已過期',
    'fingerprint check already finished': '指紋檢測已結束',
    'too many fingerprint checks are running; wait for one to finish':
      '執行中的指紋檢測過多，請等待其中一個結束',
    'fingerprint sample cannot be retried': '此指紋樣本無法重試',
    'fingerprint retry budget is exhausted': '指紋重試預算已耗盡',
    'a model is required': '必須選擇模型',
    'invalid channel id': '渠道 ID 無效',
    'the challenge count must be between 1 and 3':
      '挑戰數量必須介於 1 和 3 之間',
    'Waiting for reply: {{seconds}}s elapsed; request timeout {{timeout}}s.':
      '等待回覆：已經過 {{seconds}} 秒，請求逾時為 {{timeout}} 秒。',
    'Retries only this failed sample using the same prompt. This sends one additional paid request within the remaining run budget.':
      '僅使用相同提示詞重試此失敗樣本。這會在剩餘執行預算內額外傳送一次付費請求。',
    'Retry sample': '重試樣本',
  },
  fr: {
    'Base URL pool': 'Pool d’URL de base',
    'One HTTP(S) URL per line, up to 16 unique addresses. Paths are preserved; credentials, query and fragment are not allowed. Empty uses Base URL or the provider default.':
      'Une URL HTTP(S) par ligne, jusqu’à 16 adresses distinctes. Les chemins sont conservés ; identifiants, paramètres de requête et fragments sont interdits. Vide : utilise l’URL de base ou celle du fournisseur par défaut.',
    'Optional HTTP(S) navigation address. Query and fragment are allowed. Empty opens the first effective Base URL.':
      'Adresse de navigation HTTP(S) facultative. Paramètres de requête et fragments autorisés. Vide : ouvre la première URL de base effective.',
    'Base URL pool must contain at most 16 URLs':
      'Le pool doit contenir au maximum 16 URL',
    'Base URL pool must not contain duplicate URLs':
      'Le pool ne doit pas contenir d’URL en double',
    'Base URLs must be HTTP(S), at most 2048 bytes, without credentials, query, fragment, control characters or backslashes':
      'Les URL de base doivent utiliser HTTP(S), faire au plus 2048 octets et ne contenir ni identifiants, paramètres de requête, fragments, caractères de contrôle ni barres obliques inverses',
    'Homepage URL must be HTTP(S), at most 2048 bytes, without credentials, control characters or backslashes':
      'L’URL d’accueil doit utiliser HTTP(S), faire au plus 2048 octets et ne contenir ni identifiants, caractères de contrôle ni barres obliques inverses',
    'Upstream address settings are only supported for OpenAI and Anthropic channels':
      'Les adresses en amont sont configurables uniquement pour les canaux OpenAI et Anthropic',
    'Upstream protocol': 'Protocole en amont',
    'Upstream protocol for Key {{id}}': 'Protocole en amont de la clé {{id}}',
    'This channel does not support a compatible upstream endpoint for this request':
      'Ce canal ne prend en charge aucun point de terminaison en amont compatible avec cette requête',
    '{{done}} of {{total}} challenges processed':
      '{{done}} défis traités sur {{total}}',
    'fingerprint request failed (HTTP {{status}})':
      'échec de la requête d’empreinte (HTTP {{status}})',
    'fingerprint request could not be completed':
      'la requête d’empreinte n’a pas pu aboutir',
    'fingerprint reference data is not available':
      'les données de référence d’empreinte sont indisponibles',
    'the reply contained no text to score':
      'la réponse ne contenait aucun texte à évaluer',
    'fingerprint check was not found or has expired':
      'la vérification d’empreinte est introuvable ou a expiré',
    'fingerprint check already finished':
      'la vérification d’empreinte est déjà terminée',
    'too many fingerprint checks are running; wait for one to finish':
      'trop de vérifications d’empreinte sont en cours ; attendez que l’une se termine',
    'fingerprint sample cannot be retried':
      'cet échantillon d’empreinte ne peut pas être relancé',
    'fingerprint retry budget is exhausted':
      'le budget de relance d’empreinte est épuisé',
    'a model is required': 'un modèle est requis',
    'invalid channel id': 'identifiant de canal invalide',
    'the challenge count must be between 1 and 3':
      'le nombre de défis doit être compris entre 1 et 3',
    'Waiting for reply: {{seconds}}s elapsed; request timeout {{timeout}}s.':
      'En attente : {{seconds}} s écoulées ; délai de la requête : {{timeout}} s.',
    'Retries only this failed sample using the same prompt. This sends one additional paid request within the remaining run budget.':
      'Relance uniquement cet échantillon en échec avec le même prompt. Une requête payante supplémentaire est envoyée dans la limite du budget restant.',
    'Retry sample': 'Relancer l’échantillon',
  },
  ja: {
    'Base URL pool': 'ベース URL プール',
    'One HTTP(S) URL per line, up to 16 unique addresses. Paths are preserved; credentials, query and fragment are not allowed. Empty uses Base URL or the provider default.':
      '1 行に 1 つの HTTP(S) URL を入力します。重複なしで最大 16 件です。パスは保持されます。認証情報、クエリ、フラグメントは使用できません。空欄の場合はベース URL またはプロバイダーの既定値を使用します。',
    'Optional HTTP(S) navigation address. Query and fragment are allowed. Empty opens the first effective Base URL.':
      '任意の HTTP(S) 移動先アドレスです。クエリとフラグメントを使用できます。空欄の場合は最初の有効なベース URL を開きます。',
    'Base URL pool must contain at most 16 URLs':
      'ベース URL プールは最大 16 件です',
    'Base URL pool must not contain duplicate URLs':
      'ベース URL プールに重複する URL は使用できません',
    'Base URLs must be HTTP(S), at most 2048 bytes, without credentials, query, fragment, control characters or backslashes':
      'ベース URL は HTTP(S) で 2048 バイト以内とし、認証情報、クエリ、フラグメント、制御文字、バックスラッシュは含めないでください',
    'Homepage URL must be HTTP(S), at most 2048 bytes, without credentials, control characters or backslashes':
      'ホームページ URL は HTTP(S) で 2048 バイト以内とし、認証情報、制御文字、バックスラッシュは含めないでください',
    'Upstream address settings are only supported for OpenAI and Anthropic channels':
      '上流アドレスの設定は OpenAI と Anthropic チャネルのみ対応しています',
    'Upstream protocol': '上流プロトコル',
    'Upstream protocol for Key {{id}}': 'キー {{id}} の上流プロトコル',
    'This channel does not support a compatible upstream endpoint for this request':
      'このチャネルは、このリクエストに対応する上流エンドポイントをサポートしていません',
    '{{done}} of {{total}} challenges processed':
      '{{total}} 件中 {{done}} 件のチャレンジを処理済み',
    'fingerprint request failed (HTTP {{status}})':
      'フィンガープリントのリクエストに失敗しました（HTTP {{status}}）',
    'fingerprint request could not be completed':
      'フィンガープリントのリクエストを完了できませんでした',
    'fingerprint reference data is not available':
      'フィンガープリントの参照データを利用できません',
    'the reply contained no text to score':
      '応答に採点できるテキストがありませんでした',
    'fingerprint check was not found or has expired':
      'フィンガープリント検査が見つからないか、有効期限が切れています',
    'fingerprint check already finished':
      'フィンガープリント検査はすでに終了しています',
    'too many fingerprint checks are running; wait for one to finish':
      '実行中のフィンガープリント検査が多すぎます。いずれかの終了をお待ちください',
    'fingerprint sample cannot be retried':
      'このフィンガープリントのサンプルは再試行できません',
    'fingerprint retry budget is exhausted':
      'フィンガープリントの再試行予算を使い切りました',
    'a model is required': 'モデルが必要です',
    'invalid channel id': 'チャネル ID が無効です',
    'the challenge count must be between 1 and 3':
      'チャレンジ数は 1 から 3 の間で指定してください',
    'Waiting for reply: {{seconds}}s elapsed; request timeout {{timeout}}s.':
      '応答待ち：{{seconds}} 秒経過、リクエストのタイムアウトは {{timeout}} 秒です。',
    'Retries only this failed sample using the same prompt. This sends one additional paid request within the remaining run budget.':
      '同じプロンプトでこの失敗したサンプルのみ再試行します。残りの実行予算内で、有料リクエストを追加で 1 回送信します。',
    'Retry sample': 'サンプルを再試行',
  },
  ru: {
    'Base URL pool': 'Пул базовых URL',
    'One HTTP(S) URL per line, up to 16 unique addresses. Paths are preserved; credentials, query and fragment are not allowed. Empty uses Base URL or the provider default.':
      'Один URL HTTP(S) на строку, до 16 уникальных адресов. Пути сохраняются; учётные данные, параметры запроса и фрагменты запрещены. Пустое поле использует базовый URL или адрес провайдера по умолчанию.',
    'Optional HTTP(S) navigation address. Query and fragment are allowed. Empty opens the first effective Base URL.':
      'Необязательный адрес HTTP(S) для перехода. Параметры запроса и фрагменты разрешены. Пустое поле открывает первый действующий базовый URL.',
    'Base URL pool must contain at most 16 URLs':
      'Пул базовых URL может содержать не более 16 адресов',
    'Base URL pool must not contain duplicate URLs':
      'Пул базовых URL не должен содержать дубликаты',
    'Base URLs must be HTTP(S), at most 2048 bytes, without credentials, query, fragment, control characters or backslashes':
      'Базовые URL должны использовать HTTP(S), занимать не более 2048 байт и не содержать учётных данных, параметров запроса, фрагментов, управляющих символов или обратных косых черт',
    'Homepage URL must be HTTP(S), at most 2048 bytes, without credentials, control characters or backslashes':
      'URL главной страницы должен использовать HTTP(S), занимать не более 2048 байт и не содержать учётных данных, управляющих символов или обратных косых черт',
    'Upstream address settings are only supported for OpenAI and Anthropic channels':
      'Настройки адресов провайдера доступны только для каналов OpenAI и Anthropic',
    'Upstream protocol': 'Протокол провайдера',
    'Upstream protocol for Key {{id}}': 'Протокол провайдера для ключа {{id}}',
    'This channel does not support a compatible upstream endpoint for this request':
      'Канал не поддерживает совместимую конечную точку провайдера для этого запроса',
    '{{done}} of {{total}} challenges processed':
      'Обработано заданий: {{done}} из {{total}}',
    'fingerprint request failed (HTTP {{status}})':
      'ошибка запроса проверки отпечатка (HTTP {{status}})',
    'fingerprint request could not be completed':
      'не удалось завершить запрос проверки отпечатка',
    'fingerprint reference data is not available':
      'эталонные данные отпечатка недоступны',
    'the reply contained no text to score': 'в ответе нет текста для оценки',
    'fingerprint check was not found or has expired':
      'проверка отпечатка не найдена или срок её действия истёк',
    'fingerprint check already finished': 'проверка отпечатка уже завершена',
    'too many fingerprint checks are running; wait for one to finish':
      'запущено слишком много проверок отпечатка; дождитесь завершения одной из них',
    'fingerprint sample cannot be retried':
      'этот образец проверки отпечатка нельзя повторить',
    'fingerprint retry budget is exhausted':
      'бюджет повторных проверок отпечатка исчерпан',
    'a model is required': 'необходимо выбрать модель',
    'invalid channel id': 'недопустимый ID канала',
    'the challenge count must be between 1 and 3':
      'количество заданий должно быть от 1 до 3',
    'Waiting for reply: {{seconds}}s elapsed; request timeout {{timeout}}s.':
      'Ожидание ответа: прошло {{seconds}} с; тайм-аут запроса — {{timeout}} с.',
    'Retries only this failed sample using the same prompt. This sends one additional paid request within the remaining run budget.':
      'Повторяет только этот неудачный образец с тем же промптом. Отправляется один дополнительный платный запрос в пределах оставшегося бюджета запуска.',
    'Retry sample': 'Повторить образец',
  },
  vi: {
    'Base URL pool': 'Nhóm URL cơ sở',
    'One HTTP(S) URL per line, up to 16 unique addresses. Paths are preserved; credentials, query and fragment are not allowed. Empty uses Base URL or the provider default.':
      'Mỗi dòng một URL HTTP(S), tối đa 16 địa chỉ khác nhau. Giữ nguyên đường dẫn; không cho phép thông tin xác thực, truy vấn hoặc phân đoạn. Để trống để dùng URL cơ sở hoặc mặc định của nhà cung cấp.',
    'Optional HTTP(S) navigation address. Query and fragment are allowed. Empty opens the first effective Base URL.':
      'Địa chỉ HTTP(S) tùy chọn để mở trang. Cho phép truy vấn và phân đoạn. Để trống để mở URL cơ sở có hiệu lực đầu tiên.',
    'Base URL pool must contain at most 16 URLs':
      'Nhóm URL cơ sở chỉ được chứa tối đa 16 URL',
    'Base URL pool must not contain duplicate URLs':
      'Nhóm URL cơ sở không được chứa URL trùng lặp',
    'Base URLs must be HTTP(S), at most 2048 bytes, without credentials, query, fragment, control characters or backslashes':
      'URL cơ sở phải dùng HTTP(S), tối đa 2048 byte, không chứa thông tin xác thực, truy vấn, phân đoạn, ký tự điều khiển hoặc dấu gạch chéo ngược',
    'Homepage URL must be HTTP(S), at most 2048 bytes, without credentials, control characters or backslashes':
      'URL trang chủ phải dùng HTTP(S), tối đa 2048 byte, không chứa thông tin xác thực, ký tự điều khiển hoặc dấu gạch chéo ngược',
    'Upstream address settings are only supported for OpenAI and Anthropic channels':
      'Cài đặt địa chỉ thượng nguồn chỉ được hỗ trợ cho kênh OpenAI và Anthropic',
    'Upstream protocol': 'Giao thức thượng nguồn',
    'Upstream protocol for Key {{id}}':
      'Giao thức thượng nguồn của khóa {{id}}',
    'This channel does not support a compatible upstream endpoint for this request':
      'Kênh này không hỗ trợ điểm cuối thượng nguồn tương thích với yêu cầu này',
    '{{done}} of {{total}} challenges processed':
      'Đã xử lý {{done}}/{{total}} thử thách',
    'fingerprint request failed (HTTP {{status}})':
      'yêu cầu dấu vân tay thất bại (HTTP {{status}})',
    'fingerprint request could not be completed':
      'không thể hoàn tất yêu cầu dấu vân tay',
    'fingerprint reference data is not available':
      'dữ liệu tham chiếu dấu vân tay không khả dụng',
    'the reply contained no text to score':
      'phản hồi không có văn bản để chấm điểm',
    'fingerprint check was not found or has expired':
      'không tìm thấy lần kiểm tra dấu vân tay hoặc lần kiểm tra đã hết hạn',
    'fingerprint check already finished':
      'lần kiểm tra dấu vân tay đã kết thúc',
    'too many fingerprint checks are running; wait for one to finish':
      'có quá nhiều lần kiểm tra dấu vân tay đang chạy; hãy chờ một lần kết thúc',
    'fingerprint sample cannot be retried':
      'không thể thử lại mẫu dấu vân tay này',
    'fingerprint retry budget is exhausted':
      'đã hết ngân sách thử lại dấu vân tay',
    'a model is required': 'cần chọn một mô hình',
    'invalid channel id': 'ID kênh không hợp lệ',
    'the challenge count must be between 1 and 3':
      'số thử thách phải từ 1 đến 3',
    'Waiting for reply: {{seconds}}s elapsed; request timeout {{timeout}}s.':
      'Đang chờ phản hồi: đã qua {{seconds}} giây; thời gian chờ tối đa {{timeout}} giây.',
    'Retries only this failed sample using the same prompt. This sends one additional paid request within the remaining run budget.':
      'Chỉ thử lại mẫu thất bại này với cùng lời nhắc. Thao tác gửi thêm một yêu cầu có tính phí trong ngân sách còn lại của lần chạy.',
    'Retry sample': 'Thử lại mẫu',
  },
}

for (const [locale, translations] of Object.entries(channelTranslations)) {
  Object.assign(newKeys[locale], translations)
}

const casePolicyTranslations = {
  en: {
    'Case-insensitive model IDs': 'Case-insensitive model IDs',
    'Inherit site policy': 'Inherit site policy',
    'Exact model IDs take priority. Case variants must resolve to one authorized catalog spelling; mapping and upstream spelling stay unchanged.':
      'Exact model IDs take priority. Case variants must resolve to one authorized catalog spelling; mapping and upstream spelling stay unchanged.',
    'Disabled by default. Exact model IDs take priority; only an unambiguous ASCII case variant may resolve. Channels can override this policy.':
      'Disabled by default. Exact model IDs take priority; only an unambiguous ASCII case variant may resolve. Channels can override this policy.',
  },
  zh: {
    'Case-insensitive model IDs': '模型 ID 不区分大小写',
    'Inherit site policy': '继承站点策略',
    'Exact model IDs take priority. Case variants must resolve to one authorized catalog spelling; mapping and upstream spelling stay unchanged.':
      '优先精确匹配模型 ID。大小写变体必须唯一匹配到有权限访问的目录名称；映射规则和上游名称保持不变。',
    'Disabled by default. Exact model IDs take priority; only an unambiguous ASCII case variant may resolve. Channels can override this policy.':
      '默认关闭。优先精确匹配模型 ID，仅允许无歧义的 ASCII 大小写变体匹配。渠道可覆盖此策略。',
  },
  'zh-TW': {
    'Case-insensitive model IDs': '模型 ID 不區分大小寫',
    'Inherit site policy': '繼承網站原則',
    'Exact model IDs take priority. Case variants must resolve to one authorized catalog spelling; mapping and upstream spelling stay unchanged.':
      '優先精確比對模型 ID。大小寫變體必須唯一對應至有權存取的目錄名稱；對應規則和上游名稱保持不變。',
    'Disabled by default. Exact model IDs take priority; only an unambiguous ASCII case variant may resolve. Channels can override this policy.':
      '預設停用。優先精確比對模型 ID，僅允許無歧義的 ASCII 大小寫變體比對。渠道可覆寫此原則。',
  },
  fr: {
    'Case-insensitive model IDs': 'ID de modèle insensibles à la casse',
    'Inherit site policy': 'Hériter de la politique du site',
    'Exact model IDs take priority. Case variants must resolve to one authorized catalog spelling; mapping and upstream spelling stay unchanged.':
      'Les ID exacts sont prioritaires. Une variante de casse doit correspondre à un seul nom autorisé du catalogue ; les correspondances et les noms en amont restent inchangés.',
    'Disabled by default. Exact model IDs take priority; only an unambiguous ASCII case variant may resolve. Channels can override this policy.':
      'Désactivé par défaut. Les ID exacts sont prioritaires ; seules les variantes de casse ASCII non ambiguës sont acceptées. Les canaux peuvent remplacer cette politique.',
  },
  ja: {
    'Case-insensitive model IDs': 'モデル ID の大文字・小文字を区別しない',
    'Inherit site policy': 'サイトのポリシーを継承',
    'Exact model IDs take priority. Case variants must resolve to one authorized catalog spelling; mapping and upstream spelling stay unchanged.':
      'モデル ID の完全一致を優先します。大文字・小文字の違いは、アクセスが許可されたカタログ名に一意に解決できる場合のみ認められます。マッピングと上流の表記は変更しません。',
    'Disabled by default. Exact model IDs take priority; only an unambiguous ASCII case variant may resolve. Channels can override this policy.':
      '既定では無効です。モデル ID の完全一致を優先し、曖昧さのない ASCII の大文字・小文字の違いのみ許容します。チャネルごとに上書きできます。',
  },
  ru: {
    'Case-insensitive model IDs': 'ID моделей без учёта регистра',
    'Inherit site policy': 'Наследовать политику сайта',
    'Exact model IDs take priority. Case variants must resolve to one authorized catalog spelling; mapping and upstream spelling stay unchanged.':
      'Точные ID имеют приоритет. Вариант регистра должен однозначно соответствовать разрешённому имени в каталоге; сопоставления и имена у провайдера не меняются.',
    'Disabled by default. Exact model IDs take priority; only an unambiguous ASCII case variant may resolve. Channels can override this policy.':
      'По умолчанию отключено. Точные ID имеют приоритет; допустимы только однозначные варианты регистра ASCII. Каналы могут переопределить политику.',
  },
  vi: {
    'Case-insensitive model IDs': 'ID mô hình không phân biệt hoa thường',
    'Inherit site policy': 'Kế thừa chính sách trang',
    'Exact model IDs take priority. Case variants must resolve to one authorized catalog spelling; mapping and upstream spelling stay unchanged.':
      'Ưu tiên ID mô hình khớp chính xác. Biến thể hoa thường phải khớp duy nhất với tên được phép trong danh mục; ánh xạ và tên thượng nguồn không thay đổi.',
    'Disabled by default. Exact model IDs take priority; only an unambiguous ASCII case variant may resolve. Channels can override this policy.':
      'Mặc định tắt. Ưu tiên ID mô hình khớp chính xác; chỉ chấp nhận biến thể hoa thường ASCII không mơ hồ. Kênh có thể ghi đè chính sách này.',
  },
}

for (const [locale, translations] of Object.entries(casePolicyTranslations)) {
  Object.assign(newKeys[locale], translations)
}

const attachmentAndMonitoringTranslations = {
  en: {
    'Attachments are unavailable. Reselect or remove them before sending.':
      'Attachments are unavailable. Reselect or remove them before sending.',
    'Use up to 4 attachments, 2 MiB each and 4 MiB total including chat history.':
      'Use up to 4 attachments, 2 MiB each and 4 MiB total including chat history.',
    'Supported attachments: PNG, JPEG, WebP, GIF, PDF and plain text.':
      'Supported attachments: PNG, JPEG, WebP, GIF, PDF and plain text.',
    'Attachment memory is full. Remove attachments or wait for expiry.':
      'Attachment memory is full. Remove attachments or wait for expiry.',
    'Draft attachments expired. Reselect them before sending.':
      'Draft attachments expired. Reselect them before sending.',
    'Remove expired attachments': 'Remove expired attachments',
    'Could not read attachments. Reselect them and try again.':
      'Could not read attachments. Reselect them and try again.',
    'Reselect attachments': 'Reselect attachments',
    'Replace attachments': 'Replace attachments',
    'Attachments stay in this tab for 30 idle minutes. Reloading requires reselecting them.':
      'Attachments stay in this tab for 30 idle minutes. Reloading requires reselecting them.',
    'Monitoring disabled': 'Monitoring disabled',
    'Monitoring unknown': 'Monitoring unknown',
    'Request error monitoring': 'Request error monitoring',
    'View grouped request errors and retained diagnostic evidence.':
      'View grouped request errors and retained diagnostic evidence.',
  },
  zh: {
    'Attachments are unavailable. Reselect or remove them before sending.':
      '附件不可用，请重新选择或移除后再发送。',
    'Use up to 4 attachments, 2 MiB each and 4 MiB total including chat history.':
      '包含聊天历史在内，最多使用 4 个附件，每个不超过 2 MiB，总计不超过 4 MiB。',
    'Supported attachments: PNG, JPEG, WebP, GIF, PDF and plain text.':
      '支持的附件：PNG、JPEG、WebP、GIF、PDF 和纯文本。',
    'Attachment memory is full. Remove attachments or wait for expiry.':
      '附件内存已满，请移除附件或等待其过期。',
    'Draft attachments expired. Reselect them before sending.':
      '草稿附件已过期，请重新选择后再发送。',
    'Remove expired attachments': '移除过期附件',
    'Could not read attachments. Reselect them and try again.':
      '无法读取附件，请重新选择后重试。',
    'Reselect attachments': '重新选择附件',
    'Replace attachments': '替换附件',
    'Attachments stay in this tab for 30 idle minutes. Reloading requires reselecting them.':
      '附件在此标签页空闲 30 分钟后过期。重新加载页面后需要重新选择。',
    'Monitoring disabled': '监控已禁用',
    'Monitoring unknown': '监控状态未知',
    'Request error monitoring': '请求错误监控',
    'View grouped request errors and retained diagnostic evidence.':
      '查看分组的请求错误和留存的诊断证据。',
  },
  'zh-TW': {
    'Attachments are unavailable. Reselect or remove them before sending.':
      '附件無法使用，請重新選取或移除後再傳送。',
    'Use up to 4 attachments, 2 MiB each and 4 MiB total including chat history.':
      '包含聊天記錄在內，最多使用 4 個附件，每個不超過 2 MiB，合計不超過 4 MiB。',
    'Supported attachments: PNG, JPEG, WebP, GIF, PDF and plain text.':
      '支援的附件：PNG、JPEG、WebP、GIF、PDF 和純文字。',
    'Attachment memory is full. Remove attachments or wait for expiry.':
      '附件記憶體已滿，請移除附件或等待其到期。',
    'Draft attachments expired. Reselect them before sending.':
      '草稿附件已到期，請重新選取後再傳送。',
    'Remove expired attachments': '移除到期附件',
    'Could not read attachments. Reselect them and try again.':
      '無法讀取附件，請重新選取後再試。',
    'Reselect attachments': '重新選取附件',
    'Replace attachments': '取代附件',
    'Attachments stay in this tab for 30 idle minutes. Reloading requires reselecting them.':
      '附件會在此分頁閒置 30 分鐘後到期。重新載入頁面後需要重新選取。',
    'Monitoring disabled': '監控已停用',
    'Monitoring unknown': '監控狀態未知',
    'Request error monitoring': '請求錯誤監控',
    'View grouped request errors and retained diagnostic evidence.':
      '檢視分組的請求錯誤和保留的診斷證據。',
  },
  fr: {
    'Attachments are unavailable. Reselect or remove them before sending.':
      'Pièces jointes indisponibles. Sélectionnez-les à nouveau ou retirez-les avant l’envoi.',
    'Use up to 4 attachments, 2 MiB each and 4 MiB total including chat history.':
      'Jusqu’à 4 pièces jointes, de 2 MiB chacune et 4 MiB au total, historique inclus.',
    'Supported attachments: PNG, JPEG, WebP, GIF, PDF and plain text.':
      'Pièces jointes acceptées : PNG, JPEG, WebP, GIF, PDF et texte brut.',
    'Attachment memory is full. Remove attachments or wait for expiry.':
      'La mémoire des pièces jointes est pleine. Retirez-en ou attendez leur expiration.',
    'Draft attachments expired. Reselect them before sending.':
      'Les pièces jointes du brouillon ont expiré. Sélectionnez-les à nouveau avant l’envoi.',
    'Remove expired attachments': 'Retirer les pièces jointes expirées',
    'Could not read attachments. Reselect them and try again.':
      'Lecture des pièces jointes impossible. Sélectionnez-les à nouveau et réessayez.',
    'Reselect attachments': 'Resélectionner les pièces jointes',
    'Replace attachments': 'Remplacer les pièces jointes',
    'Attachments stay in this tab for 30 idle minutes. Reloading requires reselecting them.':
      'Les pièces jointes restent dans cet onglet pendant 30 minutes d’inactivité. Après rechargement, sélectionnez-les à nouveau.',
    'Monitoring disabled': 'Surveillance désactivée',
    'Monitoring unknown': 'État de surveillance inconnu',
    'Request error monitoring': 'Surveillance des erreurs de requête',
    'View grouped request errors and retained diagnostic evidence.':
      'Afficher les erreurs de requête regroupées et les éléments de diagnostic conservés.',
  },
  ja: {
    'Attachments are unavailable. Reselect or remove them before sending.':
      '添付ファイルを利用できません。再選択するか削除してから送信してください。',
    'Use up to 4 attachments, 2 MiB each and 4 MiB total including chat history.':
      'チャット履歴を含め、添付は最大 4 件、各 2 MiB、合計 4 MiB までです。',
    'Supported attachments: PNG, JPEG, WebP, GIF, PDF and plain text.':
      '対応する添付形式：PNG、JPEG、WebP、GIF、PDF、プレーンテキスト。',
    'Attachment memory is full. Remove attachments or wait for expiry.':
      '添付用メモリがいっぱいです。添付を削除するか、有効期限までお待ちください。',
    'Draft attachments expired. Reselect them before sending.':
      '下書きの添付ファイルは有効期限切れです。再選択してから送信してください。',
    'Remove expired attachments': '期限切れの添付を削除',
    'Could not read attachments. Reselect them and try again.':
      '添付ファイルを読み取れませんでした。再選択してお試しください。',
    'Reselect attachments': '添付を再選択',
    'Replace attachments': '添付を置き換え',
    'Attachments stay in this tab for 30 idle minutes. Reloading requires reselecting them.':
      '添付ファイルはこのタブで操作がない状態が 30 分続くと失効します。再読み込み後は再選択が必要です。',
    'Monitoring disabled': '監視無効',
    'Monitoring unknown': '監視状態不明',
    'Request error monitoring': 'リクエストエラー監視',
    'View grouped request errors and retained diagnostic evidence.':
      'グループ化されたリクエストエラーと保持された診断証跡を表示します。',
  },
  ru: {
    'Attachments are unavailable. Reselect or remove them before sending.':
      'Вложения недоступны. Выберите их заново или удалите перед отправкой.',
    'Use up to 4 attachments, 2 MiB each and 4 MiB total including chat history.':
      'Не более 4 вложений: до 2 MiB каждое и до 4 MiB суммарно, включая историю чата.',
    'Supported attachments: PNG, JPEG, WebP, GIF, PDF and plain text.':
      'Допустимые вложения: PNG, JPEG, WebP, GIF, PDF и обычный текст.',
    'Attachment memory is full. Remove attachments or wait for expiry.':
      'Память вложений заполнена. Удалите вложения или дождитесь истечения срока хранения.',
    'Draft attachments expired. Reselect them before sending.':
      'Срок хранения вложений черновика истёк. Выберите их заново перед отправкой.',
    'Remove expired attachments': 'Удалить просроченные вложения',
    'Could not read attachments. Reselect them and try again.':
      'Не удалось прочитать вложения. Выберите их заново и повторите попытку.',
    'Reselect attachments': 'Выбрать вложения заново',
    'Replace attachments': 'Заменить вложения',
    'Attachments stay in this tab for 30 idle minutes. Reloading requires reselecting them.':
      'Вложения хранятся в этой вкладке до 30 минут бездействия. После перезагрузки их нужно выбрать заново.',
    'Monitoring disabled': 'Мониторинг отключён',
    'Monitoring unknown': 'Состояние мониторинга неизвестно',
    'Request error monitoring': 'Мониторинг ошибок запросов',
    'View grouped request errors and retained diagnostic evidence.':
      'Просмотр сгруппированных ошибок запросов и сохранённых диагностических данных.',
  },
  vi: {
    'Attachments are unavailable. Reselect or remove them before sending.':
      'Tệp đính kèm không khả dụng. Chọn lại hoặc xóa trước khi gửi.',
    'Use up to 4 attachments, 2 MiB each and 4 MiB total including chat history.':
      'Tối đa 4 tệp đính kèm, mỗi tệp 2 MiB và tổng cộng 4 MiB, gồm cả lịch sử trò chuyện.',
    'Supported attachments: PNG, JPEG, WebP, GIF, PDF and plain text.':
      'Tệp đính kèm được hỗ trợ: PNG, JPEG, WebP, GIF, PDF và văn bản thuần.',
    'Attachment memory is full. Remove attachments or wait for expiry.':
      'Bộ nhớ tệp đính kèm đã đầy. Xóa tệp đính kèm hoặc chờ hết hạn.',
    'Draft attachments expired. Reselect them before sending.':
      'Tệp đính kèm trong bản nháp đã hết hạn. Chọn lại trước khi gửi.',
    'Remove expired attachments': 'Xóa tệp đính kèm hết hạn',
    'Could not read attachments. Reselect them and try again.':
      'Không thể đọc tệp đính kèm. Chọn lại rồi thử lại.',
    'Reselect attachments': 'Chọn lại tệp đính kèm',
    'Replace attachments': 'Thay tệp đính kèm',
    'Attachments stay in this tab for 30 idle minutes. Reloading requires reselecting them.':
      'Tệp đính kèm được giữ trong thẻ này trong 30 phút không hoạt động. Sau khi tải lại, bạn cần chọn lại tệp.',
    'Monitoring disabled': 'Đã tắt giám sát',
    'Monitoring unknown': 'Chưa rõ trạng thái giám sát',
    'Request error monitoring': 'Giám sát lỗi yêu cầu',
    'View grouped request errors and retained diagnostic evidence.':
      'Xem lỗi yêu cầu được nhóm và bằng chứng chẩn đoán được lưu giữ.',
  },
}

for (const [locale, translations] of Object.entries(
  attachmentAndMonitoringTranslations
)) {
  Object.assign(newKeys[locale], translations)
}

// Each row follows the locale order: en, zh, zh-TW, fr, ja, ru, vi.
const retainedVerificationTranslations = [
  [
    'Failed to load verification task',
    '加载验证任务失败',
    '載入驗證工作失敗',
    'Échec du chargement de la tâche de vérification',
    '検証タスクを読み込めませんでした',
    'Не удалось загрузить задачу проверки',
    'Không thể tải tác vụ xác minh',
  ],
  [
    'Captured log set verified',
    '已验证捕获的日志集',
    '已驗證擷取的記錄集',
    'Ensemble de journaux capturé vérifié',
    '取得したログ集合を検証済み',
    'Зафиксированный набор записей подтверждён',
    'Đã xác minh tập nhật ký được ghi nhận',
  ],
  [
    'Retained log verification not confirmed',
    '留存日志验证尚未确认',
    '保留記錄的驗證尚未確認',
    'Vérification des journaux conservés non confirmée',
    '保持ログの検証は未確認です',
    'Проверка сохранённых записей не подтверждена',
    'Chưa xác nhận việc xác minh nhật ký lưu giữ',
  ],
  [
    'Verification in progress',
    '正在验证',
    '正在驗證',
    'Vérification en cours',
    '検証中',
    'Выполняется проверка',
    'Đang xác minh',
  ],
  [
    'Statistics activation is not installed. No data was changed.',
    '统计激活标记尚未安装。未更改任何数据。',
    '統計啟用標記尚未安裝。未變更任何資料。',
    'L’activation des statistiques n’est pas installée. Aucune donnée n’a été modifiée.',
    '統計の有効化がインストールされていません。データは変更されていません。',
    'Активация статистики не установлена. Данные не изменены.',
    'Chưa cài đặt kích hoạt thống kê. Không có dữ liệu nào bị thay đổi.',
  ],
  [
    'Some retained logs do not have matching durable evidence.',
    '部分留存日志没有匹配的持久化证据。',
    '部分保留記錄沒有相符的持久化證據。',
    'Certains journaux conservés n’ont pas de preuve persistante correspondante.',
    '一部の保持ログに、一致する永続的な証跡がありません。',
    'Для части сохранённых записей нет соответствующих долговременных подтверждений.',
    'Một số nhật ký lưu giữ không có bằng chứng lưu bền tương ứng.',
  ],
  [
    'The retained log set changed during the check. Run a new check.',
    '留存日志集在检查期间发生了变化。请重新检查。',
    '保留記錄集在檢查期間發生變更。請重新檢查。',
    'L’ensemble de journaux conservés a changé pendant la vérification. Relancez-la.',
    '検査中に保持ログの集合が変更されました。新しい検査を実行してください。',
    'Набор сохранённых записей изменился во время проверки. Запустите новую проверку.',
    'Tập nhật ký lưu giữ đã thay đổi trong khi kiểm tra. Hãy kiểm tra lại.',
  ],
  [
    'This check does not support ClickHouse cleanup verification.',
    '此检查不支持验证 ClickHouse 清理条件。',
    '此檢查不支援驗證 ClickHouse 清理條件。',
    'Cette vérification ne prend pas en charge la validation du nettoyage ClickHouse.',
    'この検査は ClickHouse のクリーンアップ検証に対応していません。',
    'Эта проверка не поддерживает подтверждение очистки ClickHouse.',
    'Kiểm tra này không hỗ trợ xác minh dọn dẹp ClickHouse.',
  ],
  [
    'The check could not read the required evidence. Run a new check.',
    '检查无法读取所需证据。请重新检查。',
    '檢查無法讀取所需證據。請重新檢查。',
    'La vérification n’a pas pu lire les preuves requises. Relancez-la.',
    '検査に必要な証跡を読み取れませんでした。新しい検査を実行してください。',
    'Не удалось прочитать необходимые подтверждения. Запустите новую проверку.',
    'Không thể đọc bằng chứng cần thiết. Hãy kiểm tra lại.',
  ],
  [
    'Verification was cancelled before it could be confirmed.',
    '验证在确认前已取消。',
    '驗證在確認前已取消。',
    'La vérification a été annulée avant de pouvoir être confirmée.',
    '結果を確認する前に検証がキャンセルされました。',
    'Проверка отменена до подтверждения результата.',
    'Việc xác minh đã bị hủy trước khi có thể xác nhận.',
  ],
  [
    'The verification cutoff is invalid. Start a new check.',
    '验证截止时间无效。请重新检查。',
    '驗證截止時間無效。請重新檢查。',
    'La date limite de vérification est invalide. Lancez une nouvelle vérification.',
    '検証の基準時刻が無効です。新しい検査を開始してください。',
    'Время отсечения для проверки некорректно. Запустите новую проверку.',
    'Mốc thời gian xác minh không hợp lệ. Hãy bắt đầu kiểm tra mới.',
  ],
  [
    'Verification progress could not be saved. Run a new check.',
    '无法保存验证进度。请重新检查。',
    '無法儲存驗證進度。請重新檢查。',
    'Impossible d’enregistrer la progression de la vérification. Relancez-la.',
    '検証の進行状況を保存できませんでした。新しい検査を実行してください。',
    'Не удалось сохранить ход проверки. Запустите новую проверку.',
    'Không thể lưu tiến độ xác minh. Hãy kiểm tra lại.',
  ],
  [
    'Verification was not completed or could not be confirmed. Run a new check.',
    '验证未完成或无法确认。请重新检查。',
    '驗證未完成或無法確認。請重新檢查。',
    'La vérification est inachevée ou n’a pas pu être confirmée. Relancez-la.',
    '検証が完了していないか、確認できませんでした。新しい検査を実行してください。',
    'Проверка не завершена или не подтверждена. Запустите новую проверку.',
    'Việc xác minh chưa hoàn tất hoặc chưa thể xác nhận. Hãy kiểm tra lại.',
  ],
  [
    'Retained log verification',
    '留存日志验证',
    '保留記錄驗證',
    'Vérification des journaux conservés',
    '保持ログの検証',
    'Проверка сохранённых записей',
    'Xác minh nhật ký lưu giữ',
  ],
  [
    'Check whether numeric logs currently retained in this database have matching durable statistics. This check does not import, activate or delete data.',
    '检查此数据库当前留存的数值型日志是否具有匹配的持久化统计。此检查不会导入、激活或删除数据。',
    '檢查此資料庫目前保留的數值型記錄是否具有相符的持久化統計。此檢查不會匯入、啟用或刪除資料。',
    'Vérifier si les journaux de données numériques actuellement conservés dans cette base ont des statistiques persistantes correspondantes. Cette vérification n’importe, n’active et ne supprime aucune donnée.',
    'このデータベースに現在保持されている数値ログに、一致する永続統計があるかを確認します。この検査ではデータのインポート、有効化、削除は行いません。',
    'Проверьте, есть ли для числовых записей, сохранённых сейчас в этой базе, соответствующая долговременная статистика. Проверка не импортирует, не активирует и не удаляет данные.',
    'Kiểm tra xem nhật ký số liệu hiện được lưu giữ trong cơ sở dữ liệu này có thống kê lưu bền tương ứng hay không. Kiểm tra này không nhập, kích hoạt hoặc xóa dữ liệu.',
  ],
  [
    'The start request could not be confirmed. Retry checks for an existing task without starting another check.',
    '无法确认启动请求。重试会查找现有任务，不会启动另一项检查。',
    '無法確認啟動請求。重試會尋找現有工作，不會啟動另一項檢查。',
    'La demande de démarrage n’a pas pu être confirmée. Réessayer recherche une tâche existante sans lancer une autre vérification.',
    '開始リクエストを確認できませんでした。再試行では別の検査を開始せず、既存のタスクを確認します。',
    'Не удалось подтвердить запрос на запуск. Повтор проверит наличие существующей задачи, не запуская новую проверку.',
    'Chưa thể xác nhận yêu cầu bắt đầu. Thử lại sẽ tìm tác vụ hiện có mà không bắt đầu kiểm tra khác.',
  ],
  [
    'Check retained logs',
    '检查留存日志',
    '檢查保留記錄',
    'Vérifier les journaux conservés',
    '保持ログを検査',
    'Проверить сохранённые записи',
    'Kiểm tra nhật ký lưu giữ',
  ],
  [
    'Retained log verification progress',
    '留存日志验证进度',
    '保留記錄驗證進度',
    'Progression de la vérification des journaux conservés',
    '保持ログ検証の進行状況',
    'Ход проверки сохранённых записей',
    'Tiến độ xác minh nhật ký lưu giữ',
  ],
  [
    'Snapshot time',
    '快照时间',
    '快照時間',
    'Heure de l’instantané',
    'スナップショット時刻',
    'Время снимка',
    'Thời điểm chụp',
  ],
  [
    'Log source',
    '日志来源',
    '記錄來源',
    'Source des journaux',
    'ログのソース',
    'Источник записей',
    'Nguồn nhật ký',
  ],
  [
    'Relational database',
    '关系型数据库',
    '關聯式資料庫',
    'Base de données relationnelle',
    'リレーショナルデータベース',
    'Реляционная база данных',
    'Cơ sở dữ liệu quan hệ',
  ],
  [
    'Check scope',
    '检查范围',
    '檢查範圍',
    'Périmètre de vérification',
    '検査範囲',
    'Область проверки',
    'Phạm vi kiểm tra',
  ],
  [
    'All retained numeric logs',
    '所有留存的数值型日志',
    '所有保留的數值型記錄',
    'Tous les journaux de données numériques conservés',
    '保持されているすべての数値ログ',
    'Все сохранённые числовые записи',
    'Tất cả nhật ký số liệu được lưu giữ',
  ],
  [
    'Logs before {{date}} (exclusive)',
    '{{date}} 之前的日志（不含该时刻）',
    '{{date}} 之前的記錄（不含該時刻）',
    'Journaux avant {{date}} (borne exclue)',
    '{{date}} より前のログ（その時刻を除く）',
    'Записи до {{date}} (не включая)',
    'Nhật ký trước {{date}} (không bao gồm mốc này)',
  ],
  [
    'Retained log time range',
    '留存日志时间范围',
    '保留記錄時間範圍',
    'Période des journaux conservés',
    '保持ログの時間範囲',
    'Временной диапазон сохранённых записей',
    'Khoảng thời gian nhật ký lưu giữ',
  ],
  [
    'No retained log time range',
    '无留存日志时间范围',
    '無保留記錄時間範圍',
    'Aucune période de journaux conservés',
    '保持ログの時間範囲なし',
    'Нет временного диапазона сохранённых записей',
    'Không có khoảng thời gian nhật ký lưu giữ',
  ],
  [
    '{{from}} to {{to}}',
    '{{from}} 至 {{to}}',
    '{{from}} 至 {{to}}',
    'De {{from}} à {{to}}',
    '{{from}} から {{to}}',
    'С {{from}} по {{to}}',
    'Từ {{from}} đến {{to}}',
  ],
  [
    'Retained numeric logs',
    '留存的数值型日志',
    '保留的數值型記錄',
    'Journaux de données numériques conservés',
    '保持されている数値ログ',
    'Сохранённые числовые записи',
    'Nhật ký số liệu được lưu giữ',
  ],
  [
    'Checked logs',
    '已检查日志',
    '已檢查記錄',
    'Journaux examinés',
    '検査済みログ',
    'Проверенные записи',
    'Nhật ký đã kiểm tra',
  ],
  [
    'Verified logs',
    '已验证日志',
    '已驗證記錄',
    'Journaux validés',
    '検証済みログ',
    'Подтверждённые записи',
    'Nhật ký đã xác minh',
  ],
  [
    'Blocked logs',
    '验证受阻日志',
    '驗證受阻的記錄',
    'Journaux bloqués',
    '検証が阻まれたログ',
    'Заблокированные записи',
    'Nhật ký bị chặn',
  ],
  [
    'Results describe the captured log set at the snapshot time, not a distributed freeze or proof of complete history. Changes that preserve counts and time ranges may not be detected. Logs may change after the check. Server-guarded cleanup remains the authority; this result does not authorize direct database deletion.',
    '结果描述快照时刻捕获的日志集，不代表分布式冻结，也不证明历史记录完整。保持数量和时间范围不变的修改可能无法被检测。检查后日志仍可能变化。清理仍须以服务端保护机制为准；此结果不授权直接删除数据库数据。',
    '結果描述快照時間擷取的記錄集，不代表分散式凍結，也不證明歷史記錄完整。保留數量和時間範圍不變的修改可能無法偵測。檢查後記錄仍可能變更。清理仍須以伺服器保護機制為準；此結果不授權直接刪除資料庫資料。',
    'Les résultats décrivent l’ensemble de journaux capturé à l’heure de l’instantané, sans gel distribué ni preuve d’un historique complet. Les changements qui préservent les nombres et les périodes peuvent passer inaperçus. Les journaux peuvent changer après la vérification. Seul le nettoyage protégé par le serveur fait autorité ; ce résultat n’autorise aucune suppression directe en base.',
    '結果はスナップショット時点で取得したログ集合を示すもので、分散環境の凍結や履歴の完全性の証明ではありません。件数や時間範囲が変わらない変更は検出できない場合があります。検査後もログは変化する可能性があります。クリーンアップの可否は引き続きサーバー側の保護機構が判断し、この結果はデータベースからの直接削除を許可するものではありません。',
    'Результаты описывают набор записей, зафиксированный на момент снимка, а не распределённую заморозку или доказательство полноты истории. Изменения без смены количества и временных диапазонов могут остаться незамеченными. После проверки записи могут измениться. Решение об очистке по-прежнему принимает серверный механизм защиты; результат не разрешает прямое удаление данных из базы.',
    'Kết quả mô tả tập nhật ký được ghi nhận tại thời điểm chụp, không phải việc đóng băng phân tán hay bằng chứng về lịch sử đầy đủ. Những thay đổi giữ nguyên số lượng và khoảng thời gian có thể không được phát hiện. Nhật ký có thể thay đổi sau khi kiểm tra. Cơ chế dọn dẹp được máy chủ bảo vệ vẫn là căn cứ quyết định; kết quả này không cho phép xóa trực tiếp dữ liệu trong cơ sở dữ liệu.',
  ],
]

const errorMonitorTranslations = [
  [
    'Error Monitor',
    '错误监控',
    '錯誤監控',
    'Surveillance des erreurs',
    'エラー監視',
    'Мониторинг ошибок',
    'Giám sát lỗi',
  ],
  [
    'You do not have permission to view error monitoring',
    '你没有查看错误监控的权限',
    '你沒有檢視錯誤監控的權限',
    'Vous n’avez pas l’autorisation de consulter la surveillance des erreurs',
    'エラー監視を表示する権限がありません',
    'У вас нет разрешения на просмотр мониторинга ошибок',
    'Bạn không có quyền xem giám sát lỗi',
  ],
  [
    'Failed to load error monitoring',
    '加载错误监控失败',
    '載入錯誤監控失敗',
    'Échec du chargement de la surveillance des erreurs',
    'エラー監視を読み込めませんでした',
    'Не удалось загрузить мониторинг ошибок',
    'Không thể tải giám sát lỗi',
  ],
  [
    'No request errors in this window',
    '此时间窗口内没有请求错误',
    '此時間範圍內沒有請求錯誤',
    'Aucune erreur de requête dans cette période',
    'この時間範囲にリクエストエラーはありません',
    'В этом окне нет ошибок запросов',
    'Không có lỗi yêu cầu trong khoảng thời gian này',
  ],
  [
    'Choose a time range within the last seven days ending no later than now, a valid HTTP status, and a positive channel ID.',
    '请选择最近七天内且结束时间不晚于当前时刻的时间范围、有效的 HTTP 状态码，以及正整数渠道 ID。',
    '請選擇最近七天內且結束時間不晚於目前時刻的時間範圍、有效的 HTTP 狀態碼，以及正整數渠道 ID。',
    'Choisissez une période dans les sept derniers jours se terminant au plus tard maintenant, un statut HTTP valide et un ID de canal positif.',
    '直近 7 日以内で現在以前に終了する時間範囲、有効な HTTP ステータス、正のチャネル ID を選択してください。',
    'Выберите период за последние семь дней, заканчивающийся не позже текущего момента, корректный статус HTTP и положительный ID канала.',
    'Chọn khoảng thời gian trong bảy ngày qua kết thúc không muộn hơn hiện tại, trạng thái HTTP hợp lệ và ID kênh dương.',
  ],
  [
    'Occurrences',
    '发生次数',
    '發生次數',
    'Occurrences',
    '発生件数',
    'События',
    'Số lần xảy ra',
  ],
  [
    'HTTP status',
    'HTTP 状态码',
    'HTTP 狀態碼',
    'Statut HTTP',
    'HTTP ステータス',
    'Статус HTTP',
    'Trạng thái HTTP',
  ],
  [
    'Error code',
    '错误代码',
    '錯誤代碼',
    'Code d’erreur',
    'エラーコード',
    'Код ошибки',
    'Mã lỗi',
  ],
  [
    'Protocol',
    '协议',
    '通訊協定',
    'Protocole',
    'プロトコル',
    'Протокол',
    'Giao thức',
  ],
  ['Phase', '阶段', '階段', 'Phase', 'フェーズ', 'Этап', 'Giai đoạn'],
  [
    'List truncated',
    '列表已截断',
    '清單已截斷',
    'Liste tronquée',
    'リストを切り詰め済み',
    'Список усечён',
    'Danh sách bị cắt bớt',
  ],
  [
    'First seen',
    '首次出现',
    '首次出現',
    'Première occurrence',
    '初回検出',
    'Первое появление',
    'Xuất hiện lần đầu',
  ],
  [
    'Latest seen',
    '最近出现',
    '最近出現',
    'Dernière occurrence',
    '最終検出',
    'Последнее появление',
    'Xuất hiện gần nhất',
  ],
  [
    'Evidence',
    '证据',
    '證據',
    'Éléments de preuve',
    '証跡',
    'Подтверждения',
    'Bằng chứng',
  ],
  [
    'View evidence',
    '查看证据',
    '檢視證據',
    'Voir les preuves',
    '証跡を表示',
    'Просмотреть подтверждения',
    'Xem bằng chứng',
  ],
  [
    'Permission',
    '权限',
    '權限',
    'Autorisation',
    '権限',
    'Разрешение',
    'Quyền hạn',
  ],
  [
    'Rate limit',
    '速率限制',
    '速率限制',
    'Limite de débit',
    'レート制限',
    'Ограничение частоты',
    'Giới hạn tốc độ',
  ],
  [
    'Timeout',
    '超时',
    '逾時',
    'Délai dépassé',
    'タイムアウト',
    'Тайм-аут',
    'Hết thời gian chờ',
  ],
  ['Transport', '传输', '傳輸', 'Transport', '通信', 'Передача', 'Truyền tải'],
  [
    'Model unavailable',
    '模型不可用',
    '模型無法使用',
    'Modèle indisponible',
    'モデル利用不可',
    'Модель недоступна',
    'Mô hình không khả dụng',
  ],
  ['Capacity', '容量', '容量', 'Capacité', '容量', 'Ёмкость', 'Sức chứa'],
  ['Internal', '内部', '內部', 'Interne', '内部', 'Внутренняя', 'Nội bộ'],
  [
    'These are retained operational error occurrences, not billing totals or a complete request history.',
    '这些是留存的运行错误事件，不是计费总量，也不是完整的请求历史。',
    '這些是保留的執行錯誤事件，不是計費總量，也不是完整的請求歷史。',
    'Il s’agit d’événements d’erreur opérationnelle conservés, et non de totaux de facturation ni d’un historique complet des requêtes.',
    'これは保持された運用上のエラー発生記録であり、請求の合計や完全なリクエスト履歴ではありません。',
    'Это сохранённые события рабочих ошибок, а не итоговые суммы начислений и не полная история запросов.',
    'Đây là các sự kiện lỗi vận hành được lưu giữ, không phải tổng thanh toán hay lịch sử yêu cầu đầy đủ.',
  ],
  [
    'Error capture is disabled. Previously retained occurrences may still be shown.',
    '错误采集已禁用。此前留存的事件仍可能显示。',
    '錯誤擷取已停用。先前保留的事件仍可能顯示。',
    'La capture des erreurs est désactivée. Les événements déjà conservés peuvent encore être affichés.',
    'エラー収集は無効です。以前に保持された発生記録は表示される場合があります。',
    'Сбор ошибок отключён. Ранее сохранённые события по-прежнему могут отображаться.',
    'Đã tắt thu thập lỗi. Các sự kiện đã lưu trước đó vẫn có thể được hiển thị.',
  ],
  [
    'Error-monitor coverage is incomplete.',
    '错误监控覆盖不完整。',
    '錯誤監控涵蓋範圍不完整。',
    'La couverture de surveillance des erreurs est incomplète.',
    'エラー監視の対象範囲は完全ではありません。',
    'Охват мониторинга ошибок неполный.',
    'Phạm vi giám sát lỗi chưa đầy đủ.',
  ],
  [
    'Continuous capture has not been verified.',
    '尚未验证持续采集。',
    '尚未驗證持續擷取。',
    'La continuité de la capture n’a pas été vérifiée.',
    '連続して収集できているかは未検証です。',
    'Непрерывность сбора не подтверждена.',
    'Chưa xác minh tính liên tục của việc thu thập.',
  ],
  [
    'The rolling window was truncated by capacity limits.',
    '滚动时间窗口因容量限制被截断。',
    '滾動時間範圍因容量限制而截斷。',
    'La fenêtre glissante a été tronquée par les limites de capacité.',
    '容量制限によりローリングウィンドウが切り詰められました。',
    'Скользящее окно усечено из-за ограничений ёмкости.',
    'Cửa sổ trượt đã bị cắt bớt do giới hạn sức chứa.',
  ],
  [
    'Retention: {{seconds}} seconds · Capacity: {{capacity}} occurrences',
    '保留时长：{{seconds}} 秒 · 容量：{{capacity}} 次事件',
    '保留時間：{{seconds}} 秒 · 容量：{{capacity}} 次事件',
    'Conservation : {{seconds}} secondes · Capacité : {{capacity}} événements',
    '保持期間：{{seconds}} 秒 · 容量：{{capacity}} 件',
    'Хранение: {{seconds}} секунд · Ёмкость: {{capacity}} событий',
    'Lưu giữ: {{seconds}} giây · Sức chứa: {{capacity}} sự kiện',
  ],
  [
    'Discarded occurrences: {{total}}',
    '已丢弃事件：{{total}}',
    '已捨棄事件：{{total}}',
    'Événements écartés : {{total}}',
    '破棄された発生記録：{{total}}',
    'Отброшенные события: {{total}}',
    'Sự kiện đã loại bỏ: {{total}}',
  ],
  [
    'Counter limit reached',
    '计数器已达上限',
    '計數器已達上限',
    'Limite du compteur atteinte',
    'カウンター上限に到達',
    'Достигнут предел счётчика',
    'Đã đạt giới hạn bộ đếm',
  ],
  [
    'Observed at',
    '观测时间',
    '觀測時間',
    'Observé le',
    '観測時刻',
    'Время наблюдения',
    'Thời điểm quan sát',
  ],
  [
    'Coverage started at',
    '覆盖开始时间',
    '涵蓋開始時間',
    'Début de couverture',
    '監視対象期間の開始',
    'Начало охвата',
    'Bắt đầu ghi nhận từ',
  ],
  [
    'Capacity truncation affects the window until',
    '容量截断对窗口的影响持续至',
    '容量截斷對時間範圍的影響持續至',
    'La troncature de capacité affecte la fenêtre jusqu’au',
    '容量による切り詰めが時間範囲に影響する期限',
    'Усечение по ёмкости влияет на окно до',
    'Cắt bớt do sức chứa ảnh hưởng đến cửa sổ cho đến',
  ],
  [
    'Retry index',
    '重试索引',
    '重試索引',
    'Indice de nouvelle tentative',
    '再試行インデックス',
    'Индекс повтора',
    'Chỉ số thử lại',
  ],
  [
    'Attempt sequence',
    '尝试序号',
    '嘗試序號',
    'Numéro de tentative',
    '試行シーケンス',
    'Номер попытки',
    'Thứ tự lần thử',
  ],
  [
    'Matching retained logs',
    '匹配的留存日志',
    '相符的保留記錄',
    'Journaux conservés correspondants',
    '一致する保持ログ',
    'Соответствующие сохранённые записи',
    'Nhật ký lưu giữ khớp',
  ],
  [
    'Find retained logs',
    '查找留存日志',
    '尋找保留記錄',
    'Rechercher les journaux conservés',
    '保持ログを検索',
    'Найти сохранённые записи',
    'Tìm nhật ký lưu giữ',
  ],
  [
    'No retained-log correlation is available',
    '没有可用的留存日志关联',
    '沒有可用的保留記錄關聯',
    'Aucune corrélation avec les journaux conservés disponible',
    '保持ログとの関連付けは利用できません',
    'Связь с сохранёнными записями недоступна',
    'Không có liên kết với nhật ký lưu giữ',
  ],
  [
    'Error evidence',
    '错误证据',
    '錯誤證據',
    'Preuves d’erreur',
    'エラー証跡',
    'Подтверждения ошибок',
    'Bằng chứng lỗi',
  ],
  [
    'Safe samples from the selected error group and filters',
    '所选错误组及筛选条件下的安全样本',
    '所選錯誤群組及篩選條件下的安全樣本',
    'Échantillons sécurisés du groupe d’erreurs et des filtres sélectionnés',
    '選択したエラーグループとフィルターに基づく安全なサンプル',
    'Безопасные образцы для выбранной группы ошибок и фильтров',
    'Mẫu an toàn theo nhóm lỗi và bộ lọc đã chọn',
  ],
  [
    'Error group',
    '错误组',
    '錯誤群組',
    'Groupe d’erreurs',
    'エラーグループ',
    'Группа ошибок',
    'Nhóm lỗi',
  ],
  [
    'Fingerprint',
    '指纹',
    '指紋',
    'Empreinte',
    'フィンガープリント',
    'Отпечаток',
    'Dấu vân tay',
  ],
  [
    'Failed to load error evidence',
    '加载错误证据失败',
    '載入錯誤證據失敗',
    'Échec du chargement des preuves d’erreur',
    'エラー証跡を読み込めませんでした',
    'Не удалось загрузить подтверждения ошибок',
    'Không thể tải bằng chứng lỗi',
  ],
  [
    'No retained evidence in this window',
    '此时间窗口内没有留存证据',
    '此時間範圍內沒有保留的證據',
    'Aucune preuve conservée dans cette période',
    'この時間範囲に保持された証跡はありません',
    'В этом окне нет сохранённых подтверждений',
    'Không có bằng chứng lưu giữ trong khoảng thời gian này',
  ],
  [
    'Log ID',
    '日志 ID',
    '記錄 ID',
    'ID du journal',
    'ログ ID',
    'ID записи',
    'ID nhật ký',
  ],
  [
    'Logs may have expired or may not have been recorded. A request can have multiple matching log entries.',
    '日志可能已过期或未被记录。一个请求可能有多条匹配的日志。',
    '記錄可能已到期或未被寫入。一個請求可能有多筆相符的記錄。',
    'Les journaux peuvent avoir expiré ou ne pas avoir été enregistrés. Une requête peut correspondre à plusieurs entrées de journal.',
    'ログは期限切れか、記録されていない可能性があります。1 つのリクエストに複数のログが一致する場合があります。',
    'Срок хранения записей мог истечь, либо они не были созданы. Одному запросу могут соответствовать несколько записей.',
    'Nhật ký có thể đã hết hạn hoặc chưa được ghi lại. Một yêu cầu có thể có nhiều mục nhật ký khớp.',
  ],
  [
    'Failed to load retained logs',
    '加载留存日志失败',
    '載入保留記錄失敗',
    'Échec du chargement des journaux conservés',
    '保持ログを読み込めませんでした',
    'Не удалось загрузить сохранённые записи',
    'Không thể tải nhật ký lưu giữ',
  ],
  [
    'Retained-log candidates: {{total}}',
    '候选留存日志：{{total}}',
    '候選保留記錄：{{total}}',
    'Journaux conservés candidats : {{total}}',
    '保持ログの候補：{{total}}',
    'Подходящие сохранённые записи: {{total}}',
    'Nhật ký lưu giữ tiềm năng: {{total}}',
  ],
  [
    'No matching retained logs on this page',
    '本页没有匹配的留存日志',
    '本頁沒有相符的保留記錄',
    'Aucun journal conservé correspondant sur cette page',
    'このページに一致する保持ログはありません',
    'На этой странице нет соответствующих сохранённых записей',
    'Không có nhật ký lưu giữ khớp trên trang này',
  ],
  ['Ingress', '入口', '入口', 'Entrée', '受信', 'Приём', 'Tiếp nhận'],
]

const followUpTranslationLocales = ['en', 'zh', 'zh-TW', 'fr', 'ja', 'ru', 'vi']

const gatewayResponseControlsTranslations = {
  en: {
    'Gateway response': 'Gateway response',
    'Gateway status': 'Gateway status',
    'No status': 'No status',
    'Rates to show': 'Rates to show',
    Both: 'Both',
  },
  zh: {
    'Gateway response': '网关响应',
    'Gateway status': '网关状态',
    'No status': '无状态',
    'Rates to show': '显示的速率',
    Both: '两者',
  },
  'zh-TW': {
    'Gateway response': '閘道回應',
    'Gateway status': '閘道狀態',
    'No status': '無狀態',
    'Rates to show': '顯示的速率',
    Both: '兩者',
  },
  fr: {
    'Gateway response': 'Réponse de la passerelle',
    'Gateway status': 'Statut de la passerelle',
    'No status': 'Aucun statut',
    'Rates to show': 'Débits à afficher',
    Both: 'Les deux',
  },
  ja: {
    'Gateway response': 'ゲートウェイ応答',
    'Gateway status': 'ゲートウェイの状態',
    'No status': 'ステータスなし',
    'Rates to show': '表示するレート',
    Both: '両方',
  },
  ru: {
    'Gateway response': 'Ответ шлюза',
    'Gateway status': 'Состояние шлюза',
    'No status': 'Без статуса',
    'Rates to show': 'Отображаемые скорости',
    Both: 'Обе',
  },
  vi: {
    'Gateway response': 'Phản hồi từ cổng kết nối',
    'Gateway status': 'Trạng thái cổng kết nối',
    'No status': 'Không có trạng thái',
    'Rates to show': 'Tốc độ hiển thị',
    Both: 'Cả hai',
  },
}

for (const locale of followUpTranslationLocales) {
  Object.assign(newKeys[locale], gatewayResponseControlsTranslations[locale])
}

// Wording retired in favour of plain statements of what the data covers.
// Kept only to strip the exact entries from all seven locales and to block
// re-adding them through this script.
const retiredWordingKeys = [
  'A fingerprint check sends paid requests to the selected channel. A match is a ranking against a reference bank and does not prove model identity, quality, or authenticity.',
  'Replies are not streamed. Status and elapsed request time refresh while each sample runs; output appears when its request finishes.',
  'Usage is aggregated from hourly export buckets and may lag behind live traffic.',
  'New requests count cached tokens once in totals. Historical totals may exclude cached tokens.',
  'Storage sizes may be unavailable or estimated. PostgreSQL deletion makes space reusable; returning it to the OS requires a separate VACUUM FULL or pg_repack operation, never run automatically.',
  'Refresh the preview before trying again; some changes may already have been saved.',
  'Current models for the longest channel in this tag. May not include all models from all channels.',
  'This chat could not be saved to browser storage. Your latest changes may be lost.',
  'Logs may have expired or may not have been recorded. A request can have multiple matching log entries.',
  'Totals are partial and may not include all usage.',
  'Coverage is unknown; totals may be incomplete.',
  'Totals include verified retained history; some older usage may be missing.',
  'Previous-period coverage is incomplete; comparisons may be affected.',
  'This data may be unreliable, use with caution',
  'Data comes from official vendor status pages and may be delayed. This page does not indicate the availability of this site.',
  'Results describe the captured log set at the snapshot time, not a distributed freeze or proof of complete history. Changes that preserve counts and time ranges may not be detected. Logs may change after the check. Server-guarded cleanup remains the authority; this result does not authorize direct database deletion.',
]

for (const locale of followUpTranslationLocales) {
  for (const key of retiredWordingKeys) delete newKeys[locale][key]
}

for (const translations of [
  ...retainedVerificationTranslations,
  ...errorMonitorTranslations,
]) {
  const key = translations[0]
  if (retiredWordingKeys.includes(key)) continue
  for (const [index, locale] of followUpTranslationLocales.entries()) {
    newKeys[locale][key] = translations[index]
  }
}

const plainWordingTranslations = {
  en: {
    'Usage totals cover the selected period.':
      'Usage totals cover the selected period.',
    'New request totals count cached tokens once. Historical totals use recorded token counts.':
      'New request totals count cached tokens once. Historical totals use recorded token counts.',
    'A request can have multiple matching log entries.':
      'A request can have multiple matching log entries.',
    'Storage estimates are labeled. PostgreSQL reuses deleted space; returning it to the OS requires VACUUM FULL or pg_repack.':
      'Storage estimates are labeled. PostgreSQL reuses deleted space; returning it to the OS requires VACUUM FULL or pg_repack.',
    'Refresh the preview before retrying.':
      'Refresh the preview before retrying.',
    'Model list from the channel with the most models in this tag.':
      'Model list from the channel with the most models in this tag.',
    'Browser storage could not save this chat.':
      'Browser storage could not save this chat.',
    'Data shows the status reported by official vendor pages. This site has separate availability.':
      'Data shows the status reported by official vendor pages. This site has separate availability.',
    'Verification compares retained logs with saved usage records. The freshness check detects changes to row counts and time ranges. Use server-guarded cleanup to delete logs.':
      'Verification compares retained logs with saved usage records. The freshness check detects changes to row counts and time ranges. Use server-guarded cleanup to delete logs.',
  },
  zh: {
    'Usage totals cover the selected period.': '用量总计覆盖所选时间段。',
    'New request totals count cached tokens once. Historical totals use recorded token counts.':
      '新请求的总计只计入一次缓存令牌，历史总计按当时记录的令牌数计算。',
    'A request can have multiple matching log entries.':
      '一个请求可对应多条匹配日志。',
    'Storage estimates are labeled. PostgreSQL reuses deleted space; returning it to the OS requires VACUUM FULL or pg_repack.':
      '存储估算值已标注。PostgreSQL 会复用删除数据腾出的空间；将空间归还操作系统需要执行 VACUUM FULL 或 pg_repack。',
    'Refresh the preview before retrying.': '重试前请刷新预览。',
    'Model list from the channel with the most models in this tag.':
      '模型列表来自该标签下模型最多的渠道。',
    'Browser storage could not save this chat.': '浏览器存储无法保存此对话。',
    'Data shows the status reported by official vendor pages. This site has separate availability.':
      '数据展示官方供应商页面报告的状态。本站可用性单独评估。',
    'Verification compares retained logs with saved usage records. The freshness check detects changes to row counts and time ranges. Use server-guarded cleanup to delete logs.':
      '校验结果将留存日志与已保存的用量记录进行比较。时效性检查会检测日志条数和时间范围的变化。请通过服务端保护的清理流程删除日志。',
  },
  'zh-TW': {
    'Usage totals cover the selected period.': '用量總計涵蓋所選時間範圍。',
    'New request totals count cached tokens once. Historical totals use recorded token counts.':
      '新請求的總計只計入一次快取權杖，歷史總計依當時記錄的權杖數計算。',
    'A request can have multiple matching log entries.':
      '一個請求可對應多筆相符日誌。',
    'Storage estimates are labeled. PostgreSQL reuses deleted space; returning it to the OS requires VACUUM FULL or pg_repack.':
      '儲存估算值已標示。PostgreSQL 會重複使用刪除資料騰出的空間；將空間歸還作業系統需要執行 VACUUM FULL 或 pg_repack。',
    'Refresh the preview before retrying.': '重試前請重新整理預覽。',
    'Model list from the channel with the most models in this tag.':
      '模型清單來自此標籤下模型最多的通道。',
    'Browser storage could not save this chat.':
      '瀏覽器儲存空間無法儲存此對話。',
    'Data shows the status reported by official vendor pages. This site has separate availability.':
      '資料顯示官方供應商頁面回報的狀態。本站可用性另行評估。',
    'Verification compares retained logs with saved usage records. The freshness check detects changes to row counts and time ranges. Use server-guarded cleanup to delete logs.':
      '驗證結果會將留存日誌與已儲存的用量記錄進行比較。時效性檢查會偵測日誌筆數和時間範圍的變化。請透過伺服器保護的清理流程刪除日誌。',
  },
  fr: {
    'Usage totals cover the selected period.':
      'Les totaux d’utilisation couvrent la période sélectionnée.',
    'New request totals count cached tokens once. Historical totals use recorded token counts.':
      'Les nouveaux totaux de requêtes comptent les tokens en cache une seule fois. Les totaux historiques utilisent les nombres de tokens enregistrés.',
    'A request can have multiple matching log entries.':
      'Une requête peut correspondre à plusieurs entrées de journal.',
    'Storage estimates are labeled. PostgreSQL reuses deleted space; returning it to the OS requires VACUUM FULL or pg_repack.':
      'Les estimations de stockage sont signalées. PostgreSQL réutilise l’espace libéré par les suppressions ; le rendre au système d’exploitation nécessite VACUUM FULL ou pg_repack.',
    'Refresh the preview before retrying.':
      'Actualisez l’aperçu avant de réessayer.',
    'Model list from the channel with the most models in this tag.':
      'La liste des modèles provient du canal qui contient le plus de modèles dans ce tag.',
    'Browser storage could not save this chat.':
      'Le stockage du navigateur n’a pas pu enregistrer cette conversation.',
    'Data shows the status reported by official vendor pages. This site has separate availability.':
      'Les données présentent l’état signalé par les pages officielles des fournisseurs. La disponibilité de ce site est distincte.',
    'Verification compares retained logs with saved usage records. The freshness check detects changes to row counts and time ranges. Use server-guarded cleanup to delete logs.':
      'La vérification compare les journaux conservés aux enregistrements d’utilisation sauvegardés. Le contrôle de fraîcheur détecte les changements du nombre de lignes et des plages temporelles. Utilisez le nettoyage protégé par le serveur pour supprimer les journaux.',
  },
  ja: {
    'Usage totals cover the selected period.':
      '使用量の合計は選択した期間を対象とします。',
    'New request totals count cached tokens once. Historical totals use recorded token counts.':
      '新しいリクエストの合計ではキャッシュ済みトークンを 1 回だけ数えます。過去の合計は記録されたトークン数を使用します。',
    'A request can have multiple matching log entries.':
      '1 つのリクエストに複数のログが一致する場合があります。',
    'Storage estimates are labeled. PostgreSQL reuses deleted space; returning it to the OS requires VACUUM FULL or pg_repack.':
      '保存容量の推定値はその旨を表示します。PostgreSQL は削除で空いた領域を再利用します。OS に領域を返すには VACUUM FULL または pg_repack が必要です。',
    'Refresh the preview before retrying.':
      '再試行する前にプレビューを更新してください。',
    'Model list from the channel with the most models in this tag.':
      'モデル一覧は、このタグで最も多くのモデルを持つチャネルのものです。',
    'Browser storage could not save this chat.':
      'ブラウザの保存領域にこのチャットを保存できませんでした。',
    'Data shows the status reported by official vendor pages. This site has separate availability.':
      '公式ベンダーページが報告する状態を表示します。このサイトの稼働状況は別です。',
    'Verification compares retained logs with saved usage records. The freshness check detects changes to row counts and time ranges. Use server-guarded cleanup to delete logs.':
      '検証では保持されたログと保存済みの使用量記録を照合します。鮮度チェックは行数と時間範囲の変化を検出します。ログを削除するには、サーバー側で保護されたクリーンアップを使用してください。',
  },
  ru: {
    'Usage totals cover the selected period.':
      'Итоги использования охватывают выбранный период.',
    'New request totals count cached tokens once. Historical totals use recorded token counts.':
      'В новых итогах запросов кэшированные токены учитываются один раз. В исторических итогах используются записанные значения токенов.',
    'A request can have multiple matching log entries.':
      'Одному запросу могут соответствовать несколько записей.',
    'Storage estimates are labeled. PostgreSQL reuses deleted space; returning it to the OS requires VACUUM FULL or pg_repack.':
      'Оценочные размеры хранилища помечены как оценки. PostgreSQL повторно использует место, освобождённое при удалении; чтобы вернуть его операционной системе, нужны VACUUM FULL или pg_repack.',
    'Refresh the preview before retrying.':
      'Обновите предпросмотр перед повторной попыткой.',
    'Model list from the channel with the most models in this tag.':
      'Список моделей взят из канала с наибольшим числом моделей в этом теге.',
    'Browser storage could not save this chat.':
      'Хранилище браузера не смогло сохранить этот чат.',
    'Data shows the status reported by official vendor pages. This site has separate availability.':
      'Данные показывают статус, сообщённый на официальных страницах поставщиков. Доступность этого сайта оценивается отдельно.',
    'Verification compares retained logs with saved usage records. The freshness check detects changes to row counts and time ranges. Use server-guarded cleanup to delete logs.':
      'Проверка сопоставляет сохранённые журналы с сохранёнными записями использования. Проверка актуальности обнаруживает изменения числа строк и временных диапазонов. Для удаления журналов используйте очистку с серверной защитой.',
  },
  vi: {
    'Usage totals cover the selected period.':
      'Tổng mức sử dụng bao gồm khoảng thời gian đã chọn.',
    'New request totals count cached tokens once. Historical totals use recorded token counts.':
      'Tổng của các yêu cầu mới chỉ tính token đã lưu đệm một lần. Tổng lịch sử dùng số token đã ghi lại.',
    'A request can have multiple matching log entries.':
      'Một yêu cầu có thể khớp nhiều mục nhật ký.',
    'Storage estimates are labeled. PostgreSQL reuses deleted space; returning it to the OS requires VACUUM FULL or pg_repack.':
      'Giá trị ước tính của dung lượng lưu trữ được ghi rõ. PostgreSQL tái sử dụng dung lượng do xóa dữ liệu giải phóng; để trả lại cho hệ điều hành cần VACUUM FULL hoặc pg_repack.',
    'Refresh the preview before retrying.':
      'Hãy làm mới bản xem trước trước khi thử lại.',
    'Model list from the channel with the most models in this tag.':
      'Danh sách mô hình lấy từ kênh có nhiều mô hình nhất trong thẻ này.',
    'Browser storage could not save this chat.':
      'Bộ nhớ trình duyệt không thể lưu đoạn chat này.',
    'Data shows the status reported by official vendor pages. This site has separate availability.':
      'Dữ liệu hiển thị trạng thái do các trang chính thức của nhà cung cấp báo cáo. Tình trạng khả dụng của trang này được đánh giá riêng.',
    'Verification compares retained logs with saved usage records. The freshness check detects changes to row counts and time ranges. Use server-guarded cleanup to delete logs.':
      'Quá trình xác minh đối chiếu nhật ký được lưu giữ với bản ghi sử dụng đã lưu. Kiểm tra tính cập nhật phát hiện thay đổi về số dòng và khoảng thời gian. Hãy dùng chức năng dọn dẹp có bảo vệ phía máy chủ để xóa nhật ký.',
  },
}

for (const [locale, translations] of Object.entries(plainWordingTranslations)) {
  Object.assign(newKeys[locale], translations)
}

const modelPriorityGuideTranslations = {
  en: {
    'Model priority overrides channel priority for models with a saved model order.':
      'Model priority overrides channel priority for models with a saved model order.',
    'Model priority': 'Model priority',
    'Model priority override': 'Model priority override',
    'Model + group': 'Model + group',
    'Model + all groups': 'Model + all groups',
    'Channel priority': 'Channel priority',
    'Model priorities saved': 'Model priorities saved',
    'Reset this scope': 'Reset this scope',
    'Reset model priority?': 'Reset model priority?',
    'Remove overrides for this model and scope? Inherited priorities will apply.':
      'Remove overrides for this model and scope? Inherited priorities will apply.',
    'Model priority scope reset': 'Model priority scope reset',
    'Failed to load model priorities': 'Failed to load model priorities',
    'Model priorities changed. Refresh and try again.':
      'Model priorities changed. Refresh and try again.',
    'Invalid model priority move': 'Invalid model priority move',
  },
  zh: {
    'Model priority overrides channel priority for models with a saved model order.':
      '已设置模型优先级的模型会优先使用模型优先级，而不是渠道优先级。',
    'Model priority': '模型优先级',
    'Model priority override': '模型优先级覆盖',
    'Model + group': '模型 + 分组',
    'Model + all groups': '模型 + 所有分组',
    'Channel priority': '渠道优先级',
    'Model priorities saved': '模型优先级已保存',
    'Reset this scope': '重置此范围',
    'Reset model priority?': '重置模型优先级？',
    'Remove overrides for this model and scope? Inherited priorities will apply.':
      '移除此模型和范围的覆盖设置？移除后将使用继承的优先级。',
    'Model priority scope reset': '模型优先级范围已重置',
    'Failed to load model priorities': '模型优先级加载失败',
    'Model priorities changed. Refresh and try again.':
      '模型优先级已更改。请刷新后重试。',
    'Invalid model priority move': '模型优先级调整无效',
  },
  'zh-TW': {
    'Model priority overrides channel priority for models with a saved model order.':
      '已設定模型優先級的模型會優先使用模型優先級，而不是通道優先級。',
    'Model priority': '模型優先級',
    'Model priority override': '模型優先級覆寫',
    'Model + group': '模型 + 群組',
    'Model + all groups': '模型 + 所有群組',
    'Channel priority': '通道優先級',
    'Model priorities saved': '模型優先級已儲存',
    'Reset this scope': '重設此範圍',
    'Reset model priority?': '重設模型優先級？',
    'Remove overrides for this model and scope? Inherited priorities will apply.':
      '移除此模型和範圍的覆寫設定？移除後將使用繼承的優先級。',
    'Model priority scope reset': '模型優先級範圍已重設',
    'Failed to load model priorities': '模型優先級載入失敗',
    'Model priorities changed. Refresh and try again.':
      '模型優先級已變更。請重新整理後再試。',
    'Invalid model priority move': '模型優先級調整無效',
  },
  fr: {
    'Model priority overrides channel priority for models with a saved model order.':
      'Pour les modèles avec un ordre enregistré, la priorité du modèle remplace celle du canal.',
    'Model priority': 'Priorité du modèle',
    'Model priority override': 'Priorité du modèle personnalisée',
    'Model + group': 'Modèle + groupe',
    'Model + all groups': 'Modèle + tous les groupes',
    'Channel priority': 'Priorité du canal',
    'Model priorities saved': 'Priorités des modèles enregistrées',
    'Reset this scope': 'Réinitialiser cette portée',
    'Reset model priority?': 'Réinitialiser la priorité du modèle ?',
    'Remove overrides for this model and scope? Inherited priorities will apply.':
      'Supprimer les priorités définies pour ce modèle et cette portée ? Les priorités héritées seront appliquées.',
    'Model priority scope reset': 'Priorité du modèle réinitialisée',
    'Failed to load model priorities':
      'Échec du chargement des priorités du modèle',
    'Model priorities changed. Refresh and try again.':
      'Les priorités des modèles ont changé. Actualisez la page et réessayez.',
    'Invalid model priority move': 'Déplacement de priorité du modèle invalide',
  },
  ja: {
    'Model priority overrides channel priority for models with a saved model order.':
      '優先順位を設定したモデルでは、モデルの優先順位がチャンネルの優先順位より優先されます。',
    'Model priority': 'モデルの優先順位',
    'Model priority override': 'モデル優先順位の上書き',
    'Model + group': 'モデル + グループ',
    'Model + all groups': 'モデル + 全グループ',
    'Channel priority': 'チャンネルの優先順位',
    'Model priorities saved': 'モデルの優先順位を保存しました',
    'Reset this scope': 'この範囲をリセット',
    'Reset model priority?': 'モデルの優先順位をリセットしますか？',
    'Remove overrides for this model and scope? Inherited priorities will apply.':
      'このモデルと範囲の上書きを削除しますか？削除後は継承した優先順位が適用されます。',
    'Model priority scope reset': 'モデルの優先順位をリセットしました',
    'Failed to load model priorities': 'モデルの優先順位を読み込めませんでした',
    'Model priorities changed. Refresh and try again.':
      'モデルの優先順位が変更されました。更新してからやり直してください。',
    'Invalid model priority move': 'モデルの優先順位の移動が無効です',
  },
  ru: {
    'Model priority overrides channel priority for models with a saved model order.':
      'Для моделей с сохранённым порядком приоритет модели заменяет приоритет канала.',
    'Model priority': 'Приоритет модели',
    'Model priority override': 'Приоритет модели переопределён',
    'Model + group': 'Модель + группа',
    'Model + all groups': 'Модель + все группы',
    'Channel priority': 'Приоритет канала',
    'Model priorities saved': 'Приоритеты моделей сохранены',
    'Reset this scope': 'Сбросить эту область',
    'Reset model priority?': 'Сбросить приоритет модели?',
    'Remove overrides for this model and scope? Inherited priorities will apply.':
      'Удалить переопределения для этой модели и области? Будут применены унаследованные приоритеты.',
    'Model priority scope reset': 'Приоритет модели сброшен',
    'Failed to load model priorities':
      'Не удалось загрузить приоритеты моделей',
    'Model priorities changed. Refresh and try again.':
      'Приоритеты моделей изменились. Обновите страницу и повторите попытку.',
    'Invalid model priority move': 'Недопустимое изменение приоритета модели',
  },
  vi: {
    'Model priority overrides channel priority for models with a saved model order.':
      'Với mô hình đã lưu thứ tự, độ ưu tiên của mô hình thay thế độ ưu tiên của kênh.',
    'Model priority': 'Độ ưu tiên mô hình',
    'Model priority override': 'Ghi đè độ ưu tiên mô hình',
    'Model + group': 'Mô hình + nhóm',
    'Model + all groups': 'Mô hình + tất cả nhóm',
    'Channel priority': 'Độ ưu tiên kênh',
    'Model priorities saved': 'Đã lưu độ ưu tiên mô hình',
    'Reset this scope': 'Đặt lại phạm vi này',
    'Reset model priority?': 'Đặt lại độ ưu tiên mô hình?',
    'Remove overrides for this model and scope? Inherited priorities will apply.':
      'Xóa các mức ưu tiên ghi đè cho mô hình và phạm vi này? Các mức ưu tiên kế thừa sẽ được áp dụng.',
    'Model priority scope reset': 'Đã đặt lại phạm vi ưu tiên mô hình',
    'Failed to load model priorities': 'Không tải được độ ưu tiên mô hình',
    'Model priorities changed. Refresh and try again.':
      'Độ ưu tiên mô hình đã thay đổi. Hãy làm mới trang rồi thử lại.',
    'Invalid model priority move':
      'Thao tác đổi độ ưu tiên mô hình không hợp lệ',
  },
}

for (const locale of followUpTranslationLocales) {
  Object.assign(newKeys[locale], modelPriorityGuideTranslations[locale])
}

const rawLogCapacityTranslations = {
  en: {
    'Request content capacity (GB)': 'Request content capacity (GB)',
    'Zero disables the capacity limit. 1 GB is 1,000,000,000 captured bytes. Capacity and day retention remove the oldest eligible content independently.':
      'Zero disables the capacity limit. 1 GB is 1,000,000,000 captured bytes. Capacity and day retention remove the oldest eligible content independently.',
    'Captured request content: {{used}}, measured {{time}}':
      'Captured request content: {{used}}, measured {{time}}',
    'Request content capacity: {{limit}}':
      'Request content capacity: {{limit}}',
    'Request content usage has not been measured on this node':
      'Request content usage has not been measured on this node',
    'Capacity counts original captured JSON bytes. Database allocation is shown separately below.':
      'Capacity counts original captured JSON bytes. Database allocation is shown separately below.',
    'Request content maintenance is pending':
      'Request content maintenance is pending',
    'Request content maintenance completed at {{time}}':
      'Request content maintenance completed at {{time}}',
    'Request content maintenance is deferred while writers are active':
      'Request content maintenance is deferred while writers are active',
    'Deleted request content space is reusable inside the database':
      'Deleted request content space is reusable inside the database',
    'ClickHouse is waiting to remove inactive request content parts':
      'ClickHouse is waiting to remove inactive request content parts',
    'Request content maintenance failed; the next scheduled attempt will retry':
      'Request content maintenance failed; the next scheduled attempt will retry',
    'Request content capacity must be a whole number of bytes between 0 and 9007199254740991':
      'Request content capacity must be a whole number of bytes between 0 and 9007199254740991',
  },
  zh: {
    'Request content capacity (GB)': '原始请求日志容量上限（GB）',
    'Zero disables the capacity limit. 1 GB is 1,000,000,000 captured bytes. Capacity and day retention remove the oldest eligible content independently.':
      '0 表示不限制容量。1 GB 为 1,000,000,000 字节的采集内容。容量限制与按天保留各自清理符合条件的最旧内容。',
    'Captured request content: {{used}}, measured {{time}}':
      '已采集请求内容：{{used}}，统计时间 {{time}}',
    'Request content capacity: {{limit}}': '原始请求日志容量上限：{{limit}}',
    'Request content usage has not been measured on this node':
      '此节点尚未统计请求内容用量',
    'Capacity counts original captured JSON bytes. Database allocation is shown separately below.':
      '容量按原始采集 JSON 的字节数统计。数据库实际分配空间单独列于下方。',
    'Request content maintenance is pending': '原始请求日志维护待执行',
    'Request content maintenance completed at {{time}}':
      '原始请求日志维护完成于 {{time}}',
    'Request content maintenance is deferred while writers are active':
      '存在活跃写入，原始请求日志维护已延后',
    'Deleted request content space is reusable inside the database':
      '已删除请求内容的空间可在数据库内部复用',
    'ClickHouse is waiting to remove inactive request content parts':
      'ClickHouse 正等待移除不活跃的请求内容数据分片',
    'Request content maintenance failed; the next scheduled attempt will retry':
      '原始请求日志维护失败，将在下次计划执行时重试',
    'Request content capacity must be a whole number of bytes between 0 and 9007199254740991':
      '原始请求日志容量必须为 0 到 9007199254740991 之间的整数字节数',
  },
  'zh-TW': {
    'Request content capacity (GB)': '原始請求日誌容量上限（GB）',
    'Zero disables the capacity limit. 1 GB is 1,000,000,000 captured bytes. Capacity and day retention remove the oldest eligible content independently.':
      '0 表示不限制容量。1 GB 為 1,000,000,000 位元組的擷取內容。容量限制與按天保留各自清理符合條件的最舊內容。',
    'Captured request content: {{used}}, measured {{time}}':
      '已擷取請求內容：{{used}}，統計時間 {{time}}',
    'Request content capacity: {{limit}}': '原始請求日誌容量上限：{{limit}}',
    'Request content usage has not been measured on this node':
      '此節點尚未統計請求內容用量',
    'Capacity counts original captured JSON bytes. Database allocation is shown separately below.':
      '容量依原始擷取 JSON 的位元組數統計。資料庫實際配置空間另列於下方。',
    'Request content maintenance is pending': '原始請求日誌維護待執行',
    'Request content maintenance completed at {{time}}':
      '原始請求日誌維護完成於 {{time}}',
    'Request content maintenance is deferred while writers are active':
      '存在活躍寫入，原始請求日誌維護已延後',
    'Deleted request content space is reusable inside the database':
      '已刪除請求內容的空間可在資料庫內部重複使用',
    'ClickHouse is waiting to remove inactive request content parts':
      'ClickHouse 正等待移除非活躍的請求內容資料分片',
    'Request content maintenance failed; the next scheduled attempt will retry':
      '原始請求日誌維護失敗，將於下次排程執行時重試',
    'Request content capacity must be a whole number of bytes between 0 and 9007199254740991':
      '原始請求日誌容量必須為 0 到 9007199254740991 之間的整數位元組數',
  },
  fr: {
    'Request content capacity (GB)': 'Capacité du contenu des requêtes (Go)',
    'Zero disables the capacity limit. 1 GB is 1,000,000,000 captured bytes. Capacity and day retention remove the oldest eligible content independently.':
      'Zéro désactive la limite. 1 Go vaut 1 000 000 000 octets capturés. La capacité et la durée de conservation suppriment indépendamment le contenu admissible le plus ancien.',
    'Captured request content: {{used}}, measured {{time}}':
      'Contenu capturé : {{used}}, mesuré le {{time}}',
    'Request content capacity: {{limit}}':
      'Capacité du contenu des requêtes : {{limit}}',
    'Request content usage has not been measured on this node':
      'Le volume du contenu des requêtes n’a pas encore été mesuré sur ce nœud',
    'Capacity counts original captured JSON bytes. Database allocation is shown separately below.':
      'La capacité compte les octets JSON capturés d’origine. L’espace alloué par la base est indiqué séparément ci-dessous.',
    'Request content maintenance is pending':
      'Maintenance du contenu des requêtes en attente',
    'Request content maintenance completed at {{time}}':
      'Maintenance du contenu des requêtes terminée le {{time}}',
    'Request content maintenance is deferred while writers are active':
      'Maintenance du contenu reportée pendant les écritures actives',
    'Deleted request content space is reusable inside the database':
      'L’espace du contenu supprimé est réutilisable dans la base de données',
    'ClickHouse is waiting to remove inactive request content parts':
      'ClickHouse attend la suppression des parties inactives du contenu des requêtes',
    'Request content maintenance failed; the next scheduled attempt will retry':
      'Échec de la maintenance du contenu ; nouvelle tentative à la prochaine exécution planifiée',
    'Request content capacity must be a whole number of bytes between 0 and 9007199254740991':
      'La capacité du contenu doit être un nombre entier d’octets entre 0 et 9007199254740991',
  },
  ja: {
    'Request content capacity (GB)': '元のリクエストログの容量上限（GB）',
    'Zero disables the capacity limit. 1 GB is 1,000,000,000 captured bytes. Capacity and day retention remove the oldest eligible content independently.':
      '0 は容量制限なしです。1 GB は記録した内容の 1,000,000,000 バイトです。容量制限と保存日数は、それぞれ条件を満たす最も古い内容を削除します。',
    'Captured request content: {{used}}, measured {{time}}':
      '記録したリクエスト内容：{{used}}、計測日時 {{time}}',
    'Request content capacity: {{limit}}':
      'リクエスト内容の容量上限：{{limit}}',
    'Request content usage has not been measured on this node':
      'このノードではリクエスト内容の使用量がまだ計測されていません',
    'Capacity counts original captured JSON bytes. Database allocation is shown separately below.':
      '容量は元の記録済み JSON のバイト数です。データベースの割り当て容量は下に別途表示します。',
    'Request content maintenance is pending':
      'リクエスト内容のメンテナンス待ち',
    'Request content maintenance completed at {{time}}':
      'リクエスト内容のメンテナンス完了日時：{{time}}',
    'Request content maintenance is deferred while writers are active':
      '書き込み処理中のためリクエスト内容のメンテナンスを延期しています',
    'Deleted request content space is reusable inside the database':
      '削除したリクエスト内容の領域はデータベース内部で再利用できます',
    'ClickHouse is waiting to remove inactive request content parts':
      'ClickHouse は非アクティブなリクエスト内容パーツの削除を待っています',
    'Request content maintenance failed; the next scheduled attempt will retry':
      'リクエスト内容のメンテナンスに失敗しました。次回の定期実行で再試行します',
    'Request content capacity must be a whole number of bytes between 0 and 9007199254740991':
      'リクエスト内容の容量は 0 から 9007199254740991 までの整数バイトで指定してください',
  },
  ru: {
    'Request content capacity (GB)': 'Лимит объёма содержимого запросов (ГБ)',
    'Zero disables the capacity limit. 1 GB is 1,000,000,000 captured bytes. Capacity and day retention remove the oldest eligible content independently.':
      'Ноль отключает лимит. 1 ГБ — это 1 000 000 000 записанных байт. Лимит объёма и срок хранения независимо удаляют самое старое допустимое содержимое.',
    'Captured request content: {{used}}, measured {{time}}':
      'Записанное содержимое запросов: {{used}}, измерено {{time}}',
    'Request content capacity: {{limit}}':
      'Лимит объёма содержимого запросов: {{limit}}',
    'Request content usage has not been measured on this node':
      'Объём содержимого запросов на этом узле ещё не измерен',
    'Capacity counts original captured JSON bytes. Database allocation is shown separately below.':
      'Объём считается по исходным записанным байтам JSON. Место, выделенное базой данных, показано отдельно ниже.',
    'Request content maintenance is pending':
      'Обслуживание содержимого запросов ожидает выполнения',
    'Request content maintenance completed at {{time}}':
      'Обслуживание содержимого запросов завершено {{time}}',
    'Request content maintenance is deferred while writers are active':
      'Обслуживание содержимого отложено до завершения активных записей',
    'Deleted request content space is reusable inside the database':
      'Место удалённого содержимого можно повторно использовать внутри базы данных',
    'ClickHouse is waiting to remove inactive request content parts':
      'ClickHouse ожидает удаления неактивных частей содержимого запросов',
    'Request content maintenance failed; the next scheduled attempt will retry':
      'Ошибка обслуживания содержимого; повтор при следующем запуске по расписанию',
    'Request content capacity must be a whole number of bytes between 0 and 9007199254740991':
      'Лимит содержимого запросов должен быть целым числом байт от 0 до 9007199254740991',
  },
  vi: {
    'Request content capacity (GB)':
      'Giới hạn dung lượng nội dung yêu cầu (GB)',
    'Zero disables the capacity limit. 1 GB is 1,000,000,000 captured bytes. Capacity and day retention remove the oldest eligible content independently.':
      '0 tắt giới hạn dung lượng. 1 GB là 1.000.000.000 byte đã ghi. Giới hạn dung lượng và số ngày lưu giữ độc lập xóa nội dung cũ nhất đủ điều kiện.',
    'Captured request content: {{used}}, measured {{time}}':
      'Nội dung yêu cầu đã ghi: {{used}}, đo lúc {{time}}',
    'Request content capacity: {{limit}}':
      'Giới hạn dung lượng nội dung yêu cầu: {{limit}}',
    'Request content usage has not been measured on this node':
      'Chưa đo dung lượng nội dung yêu cầu trên nút này',
    'Capacity counts original captured JSON bytes. Database allocation is shown separately below.':
      'Dung lượng được tính theo byte JSON gốc đã ghi. Dung lượng cơ sở dữ liệu cấp phát được hiển thị riêng bên dưới.',
    'Request content maintenance is pending':
      'Đang chờ bảo trì nội dung yêu cầu',
    'Request content maintenance completed at {{time}}':
      'Đã hoàn tất bảo trì nội dung yêu cầu lúc {{time}}',
    'Request content maintenance is deferred while writers are active':
      'Hoãn bảo trì nội dung yêu cầu khi vẫn có tác vụ ghi đang hoạt động',
    'Deleted request content space is reusable inside the database':
      'Không gian nội dung đã xóa có thể tái sử dụng trong cơ sở dữ liệu',
    'ClickHouse is waiting to remove inactive request content parts':
      'ClickHouse đang chờ xóa các phần nội dung yêu cầu không còn hoạt động',
    'Request content maintenance failed; the next scheduled attempt will retry':
      'Bảo trì nội dung yêu cầu thất bại; sẽ thử lại vào lần chạy theo lịch tiếp theo',
    'Request content capacity must be a whole number of bytes between 0 and 9007199254740991':
      'Dung lượng nội dung yêu cầu phải là số byte nguyên từ 0 đến 9007199254740991',
  },
}

// Validate the reviewed capacity batch before touching any locale file. The
// hosted artifact must contain the same keys and interpolation in all seven
// languages, including backend validation messages not discovered by t().
const rawLogCapacityKeys = Object.keys(rawLogCapacityTranslations.en)
for (const locale of followUpTranslationLocales) {
  const translations = rawLogCapacityTranslations[locale]
  if (
    !translations ||
    Object.keys(translations).length !== rawLogCapacityKeys.length
  ) {
    throw new Error(
      `Incomplete raw request log capacity translations: ${locale}`
    )
  }
  for (const key of rawLogCapacityKeys) {
    const value = translations[key]
    if (typeof value !== 'string' || value.trim().length === 0) {
      throw new Error(
        `Missing raw request log capacity translation: ${locale}: ${key}`
      )
    }
    if (
      (locale === 'en' && value !== key) ||
      (locale !== 'en' && value === key)
    ) {
      throw new Error(
        `Untranslated raw request log capacity copy: ${locale}: ${key}`
      )
    }
    const placeholders = key.match(/{{[^{}]+}}/g)?.sort() ?? []
    const translatedPlaceholders = value.match(/{{[^{}]+}}/g)?.sort() ?? []
    if (
      JSON.stringify(placeholders) !== JSON.stringify(translatedPlaceholders)
    ) {
      throw new Error(
        `Invalid raw request log capacity interpolation: ${locale}: ${key}`
      )
    }
  }
  Object.assign(newKeys[locale], translations)
}

// Keep every other reviewed batch in newKeys. The optional focused mode only
// selects what is applied; it never removes or replaces the other inputs.
const rawLogCapacityOnly = process.argv.includes('--raw-log-capacity')

const keyModelSyncTranslations = {
  en: {
    'Select models separately for each Key. Fetching does not save. Apply adds only your selections to that Key and the channel catalog, preserving existing models.':
      'Select models separately for each Key. Fetching does not save. Apply adds only your selections to that Key and the channel catalog, preserving existing models.',
    'No new models selected for the channel.':
      'No new models selected for the channel.',
  },
  zh: {
    'Select models separately for each Key. Fetching does not save. Apply adds only your selections to that Key and the channel catalog, preserving existing models.':
      '每个密钥分别选择模型。获取不会保存。应用仅把所选模型添加到该密钥和渠道模型列表，并保留已有模型。',
    'No new models selected for the channel.': '未选择要添加到渠道的新模型。',
  },
  'zh-TW': {
    'Select models separately for each Key. Fetching does not save. Apply adds only your selections to that Key and the channel catalog, preserving existing models.':
      '每個金鑰分別選擇模型。擷取不會儲存。套用僅將所選模型加入該金鑰與頻道模型清單，並保留既有模型。',
    'No new models selected for the channel.': '未選擇要加入頻道的新模型。',
  },
  fr: {
    'Select models separately for each Key. Fetching does not save. Apply adds only your selections to that Key and the channel catalog, preserving existing models.':
      'Sélectionnez les modèles séparément pour chaque clé. La récupération n’enregistre rien. Appliquer ajoute uniquement vos sélections à cette clé et au catalogue du canal, en conservant les modèles existants.',
    'No new models selected for the channel.':
      'Aucun nouveau modèle sélectionné pour le canal.',
  },
  ja: {
    'Select models separately for each Key. Fetching does not save. Apply adds only your selections to that Key and the channel catalog, preserving existing models.':
      'モデルはキーごとに個別に選択します。取得しても保存されません。適用では選択したモデルのみをそのキーとチャネルのモデル一覧に追加し、既存のモデルは保持します。',
    'No new models selected for the channel.':
      'チャネルに追加するモデルが選択されていません。',
  },
  ru: {
    'Select models separately for each Key. Fetching does not save. Apply adds only your selections to that Key and the channel catalog, preserving existing models.':
      'Выбирайте модели отдельно для каждого ключа. Получение не сохраняет данные. «Применить» добавляет только выбранные модели к этому ключу и в каталог канала, сохраняя существующие модели.',
    'No new models selected for the channel.':
      'Для канала не выбрано ни одной новой модели.',
  },
  vi: {
    'Select models separately for each Key. Fetching does not save. Apply adds only your selections to that Key and the channel catalog, preserving existing models.':
      'Chọn mô hình riêng cho từng khóa. Thao tác tải không lưu lại. Áp dụng chỉ thêm các mục bạn chọn vào khóa đó và danh mục mô hình của kênh, giữ nguyên các mô hình hiện có.',
    'No new models selected for the channel.':
      'Chưa chọn mô hình mới nào cho kênh.',
  },
}

for (const locale of followUpTranslationLocales) {
  Object.assign(newKeys[locale], keyModelSyncTranslations[locale])
}

const vendorPrefixTranslations = {
  en: {
    'Map without vendor prefix': 'Map without vendor prefix',
    'Sort A-Z': 'Sort A-Z',
    'Preview vendor prefix mappings': 'Preview vendor prefix mappings',
    'Changes stay in this draft until you save.':
      'Changes stay in this draft until you save.',
    'Apply to draft': 'Apply to draft',
    '{{added}} mapping(s) added; {{replaced}} model ID(s) replaced':
      '{{added}} mapping(s) added; {{replaced}} model ID(s) replaced',
    'Model ID replacements': 'Model ID replacements',
    'Conflict resolution for {{model}}': 'Conflict resolution for {{model}}',
    'Choose conflict resolution': 'Choose conflict resolution',
    'Keep existing mapping': 'Keep existing mapping',
    'Replace existing mapping': 'Replace existing mapping',
    'Skipped duplicate short names': 'Skipped duplicate short names',
    'The draft changed. Close this preview and try again.':
      'The draft changed. Close this preview and try again.',
  },
  zh: {
    'Map without vendor prefix': '一键去除厂商前缀映射',
    'Sort A-Z': '按 A-Z 排序',
    'Preview vendor prefix mappings': '预览去前缀映射',
    'Changes stay in this draft until you save.':
      '更改仅保留在草稿中，保存后生效。',
    'Apply to draft': '应用到草稿',
    '{{added}} mapping(s) added; {{replaced}} model ID(s) replaced':
      '新增 {{added}} 条映射，替换 {{replaced}} 个模型 ID',
    'Model ID replacements': '模型 ID 替换列表',
    'Conflict resolution for {{model}}': '{{model}} 的冲突处理',
    'Choose conflict resolution': '选择冲突处理方式',
    'Keep existing mapping': '保留已有映射',
    'Replace existing mapping': '替换已有映射',
    'Skipped duplicate short names': '已跳过的重复短名',
    'The draft changed. Close this preview and try again.':
      '草稿已更改，请关闭预览后重试。',
  },
  'zh-TW': {
    'Map without vendor prefix': '一鍵移除廠商前綴對應',
    'Sort A-Z': '依 A-Z 排序',
    'Preview vendor prefix mappings': '預覽移除前綴對應',
    'Changes stay in this draft until you save.':
      '變更僅保留在草稿中，儲存後生效。',
    'Apply to draft': '套用至草稿',
    '{{added}} mapping(s) added; {{replaced}} model ID(s) replaced':
      '新增 {{added}} 筆對應，取代 {{replaced}} 個模型 ID',
    'Model ID replacements': '模型 ID 取代清單',
    'Conflict resolution for {{model}}': '{{model}} 的衝突處理',
    'Choose conflict resolution': '選擇衝突處理方式',
    'Keep existing mapping': '保留既有對應',
    'Replace existing mapping': '取代既有對應',
    'Skipped duplicate short names': '已略過的重複短名',
    'The draft changed. Close this preview and try again.':
      '草稿已變更，請關閉預覽後重試。',
  },
  fr: {
    'Map without vendor prefix': 'Créer des alias sans préfixe',
    'Sort A-Z': 'Trier de A à Z',
    'Preview vendor prefix mappings': 'Aperçu des alias sans préfixe',
    'Changes stay in this draft until you save.':
      'Les modifications restent dans ce brouillon jusqu’à l’enregistrement.',
    'Apply to draft': 'Appliquer au brouillon',
    '{{added}} mapping(s) added; {{replaced}} model ID(s) replaced':
      '{{added}} correspondance(s) ajoutée(s) ; {{replaced}} ID de modèle remplacé(s)',
    'Model ID replacements': 'Remplacements des ID de modèle',
    'Conflict resolution for {{model}}': 'Résolution du conflit pour {{model}}',
    'Choose conflict resolution': 'Choisir une résolution',
    'Keep existing mapping': 'Conserver la correspondance',
    'Replace existing mapping': 'Remplacer la correspondance',
    'Skipped duplicate short names': 'Noms courts en double ignorés',
    'The draft changed. Close this preview and try again.':
      'Le brouillon a changé. Fermez cet aperçu et réessayez.',
  },
  ja: {
    'Map without vendor prefix': 'ベンダー接頭辞なしでマッピング',
    'Sort A-Z': 'A-Z 順に並べ替え',
    'Preview vendor prefix mappings': '接頭辞を除いたマッピングのプレビュー',
    'Changes stay in this draft until you save.':
      '保存するまで変更は下書きにのみ保持されます。',
    'Apply to draft': '下書きに適用',
    '{{added}} mapping(s) added; {{replaced}} model ID(s) replaced':
      'マッピング {{added}} 件を追加、モデル ID {{replaced}} 件を置換',
    'Model ID replacements': 'モデル ID の置換一覧',
    'Conflict resolution for {{model}}': '{{model}} の競合の処理',
    'Choose conflict resolution': '競合の処理方法を選択',
    'Keep existing mapping': '既存のマッピングを保持',
    'Replace existing mapping': '既存のマッピングを置換',
    'Skipped duplicate short names': '重複した短縮名をスキップ',
    'The draft changed. Close this preview and try again.':
      '下書きが変更されました。プレビューを閉じて再試行してください。',
  },
  ru: {
    'Map without vendor prefix': 'Создать псевдонимы без префикса',
    'Sort A-Z': 'Сортировать A–Z',
    'Preview vendor prefix mappings': 'Просмотр сопоставлений без префикса',
    'Changes stay in this draft until you save.':
      'Изменения остаются в черновике до сохранения.',
    'Apply to draft': 'Применить к черновику',
    '{{added}} mapping(s) added; {{replaced}} model ID(s) replaced':
      'Добавлено сопоставлений: {{added}}; заменено ID моделей: {{replaced}}',
    'Model ID replacements': 'Замены ID моделей',
    'Conflict resolution for {{model}}': 'Разрешение конфликта для {{model}}',
    'Choose conflict resolution': 'Выберите решение конфликта',
    'Keep existing mapping': 'Сохранить текущее сопоставление',
    'Replace existing mapping': 'Заменить текущее сопоставление',
    'Skipped duplicate short names': 'Пропущенные одинаковые короткие имена',
    'The draft changed. Close this preview and try again.':
      'Черновик изменён. Закройте просмотр и повторите попытку.',
  },
  vi: {
    'Map without vendor prefix': 'Ánh xạ bỏ tiền tố nhà cung cấp',
    'Sort A-Z': 'Sắp xếp A-Z',
    'Preview vendor prefix mappings': 'Xem trước ánh xạ bỏ tiền tố',
    'Changes stay in this draft until you save.':
      'Thay đổi chỉ nằm trong bản nháp cho đến khi bạn lưu.',
    'Apply to draft': 'Áp dụng vào bản nháp',
    '{{added}} mapping(s) added; {{replaced}} model ID(s) replaced':
      'Thêm {{added}} ánh xạ; thay {{replaced}} ID mô hình',
    'Model ID replacements': 'Danh sách thay thế ID mô hình',
    'Conflict resolution for {{model}}': 'Xử lý xung đột cho {{model}}',
    'Choose conflict resolution': 'Chọn cách xử lý xung đột',
    'Keep existing mapping': 'Giữ ánh xạ hiện có',
    'Replace existing mapping': 'Thay ánh xạ hiện có',
    'Skipped duplicate short names': 'Tên ngắn trùng lặp đã bỏ qua',
    'The draft changed. Close this preview and try again.':
      'Bản nháp đã thay đổi. Đóng bản xem trước rồi thử lại.',
  },
}

const keyConcurrencyTranslations = {
  en: {
    'Key concurrency limit': 'Key concurrency limit',
    'Inherit channel concurrency': 'Inherit channel concurrency',
    'Inherited Keys share the channel limit. An independent Key limit adds capacity; 0 is unlimited.':
      'Inherited Keys share the channel limit. An independent Key limit adds capacity; 0 is unlimited.',
  },
  zh: {
    'Key concurrency limit': 'Key 并发上限',
    'Inherit channel concurrency': '继承渠道并发',
    'Inherited Keys share the channel limit. An independent Key limit adds capacity; 0 is unlimited.':
      '继承的 Key 共用渠道并发上限。独立 Key 上限叠加容量；0 表示不限。',
  },
  'zh-TW': {
    'Key concurrency limit': 'Key 並行上限',
    'Inherit channel concurrency': '繼承渠道並行上限',
    'Inherited Keys share the channel limit. An independent Key limit adds capacity; 0 is unlimited.':
      '繼承的 Key 共用渠道並行上限。獨立 Key 上限疊加容量；0 表示不限。',
  },
  fr: {
    'Key concurrency limit': 'Requêtes simultanées par clé',
    'Inherit channel concurrency': 'Hériter de la limite du canal',
    'Inherited Keys share the channel limit. An independent Key limit adds capacity; 0 is unlimited.':
      'Les clés héritées partagent la limite du canal. Une limite indépendante ajoute de la capacité ; 0 signifie illimité.',
  },
  ja: {
    'Key concurrency limit': 'キーの同時実行上限',
    'Inherit channel concurrency': 'チャネルの同時実行上限を継承',
    'Inherited Keys share the channel limit. An independent Key limit adds capacity; 0 is unlimited.':
      '継承するキーはチャネルの上限を共有します。独立したキーの上限は同時実行枠を追加し、0は無制限を表します。',
  },
  ru: {
    'Key concurrency limit': 'Лимит параллельных запросов ключа',
    'Inherit channel concurrency': 'Наследовать лимит канала',
    'Inherited Keys share the channel limit. An independent Key limit adds capacity; 0 is unlimited.':
      'Ключи с наследованием делят лимит канала. Независимый лимит ключа добавляет ёмкость; 0 означает без ограничений.',
  },
  vi: {
    'Key concurrency limit': 'Giới hạn đồng thời của khóa',
    'Inherit channel concurrency': 'Kế thừa giới hạn đồng thời của kênh',
    'Inherited Keys share the channel limit. An independent Key limit adds capacity; 0 is unlimited.':
      'Các khóa kế thừa dùng chung giới hạn của kênh. Giới hạn khóa độc lập bổ sung công suất; 0 là không giới hạn.',
  },
}

for (const [locale, translations] of Object.entries(
  keyConcurrencyTranslations
)) {
  Object.assign(newKeys[locale], translations)
}

const userStatisticsTranslations = {
  en: {
    'Total users': 'Total users',
    Normal: 'Normal',
    Banned: 'Banned',
    Filtered: 'Filtered',
    'Filtered users': 'Filtered users',
    'User statistics': 'User statistics',
    'User filters': 'User filters',
    '{{userCount}} users': '{{userCount}} users',
  },
  zh: {
    'Total users': '总用户量',
    Normal: '正常用户',
    Banned: '封禁用户',
    Filtered: '筛选用户',
    'Filtered users': '筛选用户数',
    'User statistics': '用户统计',
    'User filters': '用户筛选',
    '{{userCount}} users': '{{userCount}} 位用户',
  },
  'zh-TW': {
    'Total users': '總使用者數',
    Normal: '正常使用者',
    Banned: '已封鎖使用者',
    Filtered: '篩選使用者',
    'Filtered users': '篩選使用者數',
    'User statistics': '使用者統計',
    'User filters': '使用者篩選',
    '{{userCount}} users': '{{userCount}} 位使用者',
  },
  fr: {
    'Total users': 'Total des utilisateurs',
    Normal: 'Actifs',
    Banned: 'Bannis',
    Filtered: 'Filtrés',
    'Filtered users': 'Utilisateurs filtrés',
    'User statistics': 'Statistiques des utilisateurs',
    'User filters': 'Filtres des utilisateurs',
    '{{userCount}} users': '{{userCount}} utilisateurs',
  },
  ja: {
    'Total users': '総ユーザー数',
    Normal: '通常ユーザー',
    Banned: '利用停止ユーザー',
    Filtered: '絞り込み結果',
    'Filtered users': '絞り込みユーザー数',
    'User statistics': 'ユーザー統計',
    'User filters': 'ユーザーフィルター',
    '{{userCount}} users': '{{userCount}} 人のユーザー',
  },
  ru: {
    'Total users': 'Всего пользователей',
    Normal: 'Активные',
    Banned: 'Заблокированные',
    Filtered: 'По фильтру',
    'Filtered users': 'Пользователи по фильтру',
    'User statistics': 'Статистика пользователей',
    'User filters': 'Фильтры пользователей',
    '{{userCount}} users': 'Пользователей: {{userCount}}',
  },
  vi: {
    'Total users': 'Tổng người dùng',
    Normal: 'Bình thường',
    Banned: 'Bị cấm',
    Filtered: 'Đã lọc',
    'Filtered users': 'Người dùng đã lọc',
    'User statistics': 'Thống kê người dùng',
    'User filters': 'Bộ lọc người dùng',
    '{{userCount}} users': '{{userCount}} người dùng',
  },
}

for (const locale of followUpTranslationLocales) {
  Object.assign(newKeys[locale], vendorPrefixTranslations[locale])
  Object.assign(newKeys[locale], userStatisticsTranslations[locale])
}

const channelHiddenTranslations = {
  en: {
    Hidden_channel: 'Hidden',
    'Not hidden': 'Not hidden',
    Unhide: 'Unhide',
    'Channel hidden': 'Channel hidden',
    'Channel unhidden': 'Channel unhidden',
  },
  zh: {
    Hidden_channel: '已隐藏',
    'Not hidden': '未隐藏',
    Unhide: '取消隐藏',
    'Channel hidden': '渠道已隐藏',
    'Channel unhidden': '渠道已取消隐藏',
  },
  'zh-TW': {
    Hidden_channel: '已隱藏',
    'Not hidden': '未隱藏',
    Unhide: '取消隱藏',
    'Channel hidden': '頻道已隱藏',
    'Channel unhidden': '頻道已取消隱藏',
  },
  fr: {
    Hidden_channel: 'Masqué',
    'Not hidden': 'Non masqué',
    Unhide: 'Afficher',
    'Channel hidden': 'Canal masqué',
    'Channel unhidden': 'Canal affiché',
  },
  ja: {
    Hidden_channel: '非表示',
    'Not hidden': '非表示ではない',
    Unhide: '表示する',
    'Channel hidden': 'チャネルを非表示にしました',
    'Channel unhidden': 'チャネルを表示しました',
  },
  ru: {
    Hidden_channel: 'Скрытые',
    'Not hidden': 'Не скрытые',
    Unhide: 'Показать',
    'Channel hidden': 'Канал скрыт',
    'Channel unhidden': 'Канал снова отображается',
  },
  vi: {
    Hidden_channel: 'Đã ẩn',
    'Not hidden': 'Chưa ẩn',
    Unhide: 'Bỏ ẩn',
    'Channel hidden': 'Đã ẩn kênh',
    'Channel unhidden': 'Đã bỏ ẩn kênh',
  },
}

for (const locale of followUpTranslationLocales) {
  Object.assign(newKeys[locale], channelHiddenTranslations[locale])
}

const homepageTranslations = {
  en: {
    'The Azure Kiln': 'The Azure Kiln',
    'Intelligence, carefully crafted': 'Intelligence, carefully crafted',
    'Computation is the fire.': 'Computation is the fire.',
    'Intelligence, fired to celadon.': 'Intelligence, fired to celadon.',
    'One API. A world of intelligence. Made for what you build next.':
      'One API. A world of intelligence. Made for what you build next.',
    'Enter console': 'Enter console',
    'Explore the possibilities': 'Explore the possibilities',
    'From a spark to your next creation.':
      'From a spark to your next creation.',
    'Site age': 'Site age',
    'Site start date unavailable': 'Site start date unavailable',
    Days: 'Days',
    Hours: 'Hours',
    Minutes: 'Minutes',
    Seconds: 'Seconds',
  },
  zh: {
    'The Azure Kiln': '天青窑',
    'Intelligence, carefully crafted': '精于算，成于心',
    'Computation is the fire.': '以算为火，',
    'Intelligence, fired to celadon.': '烧一窑天青。',
    'One API. A world of intelligence. Made for what you build next.':
      '一个 API，连接万千智能。为你的下一次创造，备好窑火。',
    'Enter console': '进入控制台',
    'Explore the possibilities': '向下探索',
    'From a spark to your next creation.': '从一星火，到下一次创造。',
    'Site age': '自开窑以来',
    'Site start date unavailable': '建站日期未提供',
    Days: '天',
    Hours: '时',
    Minutes: '分',
    Seconds: '秒',
  },
  'zh-TW': {
    'The Azure Kiln': '天青窯',
    'Intelligence, carefully crafted': '精於算，成於心',
    'Computation is the fire.': '以算為火，',
    'Intelligence, fired to celadon.': '燒一窯天青。',
    'One API. A world of intelligence. Made for what you build next.':
      '一個 API，連接萬千智慧。為你的下一次創造，備好窯火。',
    'Enter console': '進入控制台',
    'Explore the possibilities': '向下探索',
    'From a spark to your next creation.': '從一星火，到下一次創造。',
    'Site age': '自開窯以來',
    'Site start date unavailable': '建站日期未提供',
    Days: '天',
    Hours: '時',
    Minutes: '分',
    Seconds: '秒',
  },
  fr: {
    'The Azure Kiln': 'Le four azur',
    'Intelligence, carefully crafted': 'L’intelligence, façonnée avec soin',
    'Computation is the fire.': 'Le calcul est le feu.',
    'Intelligence, fired to celadon.':
      'L’intelligence prend une teinte céladon.',
    'One API. A world of intelligence. Made for what you build next.':
      'Une API. Un monde d’intelligence. Pour donner vie à votre prochaine création.',
    'Enter console': 'Ouvrir la console',
    'Explore the possibilities': 'Explorer les possibilités',
    'From a spark to your next creation.':
      'D’une étincelle à votre prochaine création.',
    'Site age': 'Depuis l’ouverture',
    'Site start date unavailable': 'Date d’ouverture non fournie',
    Days: 'Jours',
    Hours: 'Heures',
    Minutes: 'Minutes',
    Seconds: 'Secondes',
  },
  ja: {
    'The Azure Kiln': '天青の窯',
    'Intelligence, carefully crafted': '知性を、丁寧にかたちに',
    'Computation is the fire.': '計算を炎に、',
    'Intelligence, fired to celadon.': '知性を天青に焼き上げる。',
    'One API. A world of intelligence. Made for what you build next.':
      'ひとつの API で、広がる知性。あなたの次の創造のために。',
    'Enter console': 'コンソールへ',
    'Explore the possibilities': '可能性を探る',
    'From a spark to your next creation.': 'ひとつの火花から、次の創造へ。',
    'Site age': '開設からの時間',
    'Site start date unavailable': '開設日は未提供です',
    Days: '日',
    Hours: '時間',
    Minutes: '分',
    Seconds: '秒',
  },
  ru: {
    'The Azure Kiln': 'Лазурная печь',
    'Intelligence, carefully crafted': 'Интеллект, созданный с заботой',
    'Computation is the fire.': 'Вычисления — огонь.',
    'Intelligence, fired to celadon.': 'Интеллект в оттенках селадона.',
    'One API. A world of intelligence. Made for what you build next.':
      'Один API. Мир интеллекта. Для вашего следующего творения.',
    'Enter console': 'Открыть консоль',
    'Explore the possibilities': 'Открыть возможности',
    'From a spark to your next creation.':
      'От искры к вашему следующему творению.',
    'Site age': 'С момента открытия',
    'Site start date unavailable': 'Дата открытия не указана',
    Days: 'Дни',
    Hours: 'Часы',
    Minutes: 'Минуты',
    Seconds: 'Секунды',
  },
  vi: {
    'The Azure Kiln': 'Lò Thiên Thanh',
    'Intelligence, carefully crafted': 'Trí tuệ, được tạo tác tận tâm',
    'Computation is the fire.': 'Lấy tính toán làm lửa.',
    'Intelligence, fired to celadon.': 'Nung trí tuệ thành men thiên thanh.',
    'One API. A world of intelligence. Made for what you build next.':
      'Một API. Cả thế giới trí tuệ. Dành cho sáng tạo tiếp theo của bạn.',
    'Enter console': 'Vào bảng điều khiển',
    'Explore the possibilities': 'Khám phá tiềm năng',
    'From a spark to your next creation.': 'Từ tia lửa đến sáng tạo tiếp theo.',
    'Site age': 'Từ ngày mở cửa',
    'Site start date unavailable': 'Chưa có ngày mở cửa',
    Days: 'Ngày',
    Hours: 'Giờ',
    Minutes: 'Phút',
    Seconds: 'Giây',
  },
}

for (const [locale, translations] of Object.entries(homepageTranslations)) {
  Object.assign(newKeys[locale], translations)
}

const keyModelCandidateTranslations = {
  en: { 'Fetch from channel': 'Fetch from channel' },
  zh: { 'Fetch from channel': '从渠道拉取' },
  'zh-TW': { 'Fetch from channel': '從渠道擷取' },
  fr: { 'Fetch from channel': 'Récupérer du canal' },
  ja: { 'Fetch from channel': 'チャネルから取得' },
  ru: { 'Fetch from channel': 'Получить из канала' },
  vi: { 'Fetch from channel': 'Lấy từ kênh' },
}

for (const [locale, translations] of Object.entries(
  keyModelCandidateTranslations
)) {
  Object.assign(newKeys[locale], translations)
}

const keyManagerPaginationTranslations = {
  en: { 'Keys per page': 'Keys per page' },
  zh: { 'Keys per page': '每页密钥数' },
  'zh-TW': { 'Keys per page': '每頁金鑰數' },
  fr: { 'Keys per page': 'Clés par page' },
  ja: { 'Keys per page': 'ページあたりのキー数' },
  ru: { 'Keys per page': 'Ключей на странице' },
  vi: { 'Keys per page': 'Số khóa mỗi trang' },
}
for (const [locale, translations] of Object.entries(
  keyManagerPaginationTranslations
)) {
  Object.assign(newKeys[locale], translations)
}

const homepageGlazeTranslations = {
  en: {
    Months: 'Months',
    Days: 'Days',
    'KILN TEMP': 'KILN TEMP',
    'Kiln temperature': 'Kiln temperature',
    'Kiln steady · READY': 'Kiln steady · READY',
    'Kiln warming · HEATING': 'Kiln warming · HEATING',
    'Kiln transformation · FORGING': 'Kiln transformation · FORGING',
    'Route intelligence through the kiln.':
      'Route intelligence through the kiln.',
    'Forge every request with intent.': 'Forge every request with intent.',
    'We shape each request like a fresh vessel —':
      'We shape each request like a fresh vessel —',
    'steady hands, at 1278°C.': 'steady hands, at 1278°C.',
    'Since opening: {{months}} {{monthLabel}} {{days}} {{dayLabel}} · {{clock}}':
      'Since opening: {{months}} {{monthLabel}} {{days}} {{dayLabel}} · {{clock}}',
  },
  zh: {
    Months: '个月',
    Days: '天',
    'KILN TEMP': '窑温 · KILN TEMP',
    'Kiln temperature': '窑温',
    'Kiln steady · READY': '窑火平稳 · READY',
    'Kiln warming · HEATING': '窑火升温 · HEATING',
    'Kiln transformation · FORGING': '窑变锻造中 · FORGING',
    'Route intelligence through the kiln.': '把路由炼成火，',
    'Forge every request with intent.': '让每次请求成器。',
    'We shape each request like a fresh vessel —':
      '每次请求都像新坯，循火成形——',
    'steady hands, at 1278°C.': '稳住火候，烧至 1278°C。',
    'Since opening: {{months}} {{monthLabel}} {{days}} {{dayLabel}} · {{clock}}':
      '自开窑以来 {{months}}{{monthLabel}} {{days}}{{dayLabel}} · {{clock}}',
  },
  'zh-TW': {
    Months: '個月',
    Days: '天',
    'KILN TEMP': '窯溫 · KILN TEMP',
    'Kiln temperature': '窯溫',
    'Kiln steady · READY': '窯火平穩 · READY',
    'Kiln warming · HEATING': '窯火升溫 · HEATING',
    'Kiln transformation · FORGING': '窯變鍛造中 · FORGING',
    'Route intelligence through the kiln.': '把路由煉成火，',
    'Forge every request with intent.': '讓每次請求成器。',
    'We shape each request like a fresh vessel —':
      '每次請求都像新坯，循火成形——',
    'steady hands, at 1278°C.': '穩住火候，燒至 1278°C。',
    'Since opening: {{months}} {{monthLabel}} {{days}} {{dayLabel}} · {{clock}}':
      '自開窯以來 {{months}}{{monthLabel}} {{days}}{{dayLabel}} · {{clock}}',
  },
  fr: {
    Months: 'Mois',
    Days: 'Jours',
    'KILN TEMP': 'TEMP. DU FOUR',
    'Kiln temperature': 'Température du four',
    'Kiln steady · READY': 'Four stable · READY',
    'Kiln warming · HEATING': 'Four en chauffe · HEATING',
    'Kiln transformation · FORGING': 'Forge en transformation · FORGING',
    'Route intelligence through the kiln.':
      'Acheminez l’intelligence par le four.',
    'Forge every request with intent.': 'Forgez chaque requête avec intention.',
    'We shape each request like a fresh vessel —':
      'Nous façonnons chaque requête comme une pièce neuve —',
    'steady hands, at 1278°C.': 'd’une main sûre, à 1278°C.',
    'Since opening: {{months}} {{monthLabel}} {{days}} {{dayLabel}} · {{clock}}':
      'Depuis l’ouverture : {{months}} {{monthLabel}} {{days}} {{dayLabel}} · {{clock}}',
  },
  ja: {
    Months: 'か月',
    Days: '日',
    'KILN TEMP': '窯の温度',
    'Kiln temperature': '窯の温度',
    'Kiln steady · READY': '窯は安定 · READY',
    'Kiln warming · HEATING': '窯を加熱中 · HEATING',
    'Kiln transformation · FORGING': '窯変鍛造中 · FORGING',
    'Route intelligence through the kiln.': 'ルーティングを窯の火で鍛える。',
    'Forge every request with intent.': '一つ一つのリクエストに意志を込める。',
    'We shape each request like a fresh vessel —':
      '新しい器を成形するように、各リクエストを整えます——',
    'steady hands, at 1278°C.': '確かな手つきで、1278°Cへ。',
    'Since opening: {{months}} {{monthLabel}} {{days}} {{dayLabel}} · {{clock}}':
      '開設から {{months}}{{monthLabel}} {{days}}{{dayLabel}} · {{clock}}',
  },
  ru: {
    Months: 'Месяцы',
    Days: 'Дни',
    'KILN TEMP': 'ТЕМПЕРАТУРА ПЕЧИ',
    'Kiln temperature': 'Температура печи',
    'Kiln steady · READY': 'Печь стабильна · READY',
    'Kiln warming · HEATING': 'Печь нагревается · HEATING',
    'Kiln transformation · FORGING': 'Преображение печи · FORGING',
    'Route intelligence through the kiln.':
      'Маршрутизируйте интеллект через печь.',
    'Forge every request with intent.': 'Куйте каждый запрос с замыслом.',
    'We shape each request like a fresh vessel —':
      'Мы формируем каждый запрос как новый сосуд —',
    'steady hands, at 1278°C.': 'уверенной рукой, при 1278°C.',
    'Since opening: {{months}} {{monthLabel}} {{days}} {{dayLabel}} · {{clock}}':
      'С момента открытия: {{months}} {{monthLabel}} {{days}} {{dayLabel}} · {{clock}}',
  },
  vi: {
    Months: 'Tháng',
    Days: 'Ngày',
    'KILN TEMP': 'NHIỆT ĐỘ LÒ',
    'Kiln temperature': 'Nhiệt độ lò',
    'Kiln steady · READY': 'Lò ổn định · READY',
    'Kiln warming · HEATING': 'Lò đang tăng nhiệt · HEATING',
    'Kiln transformation · FORGING': 'Lò đang tôi luyện · FORGING',
    'Route intelligence through the kiln.': 'Tôi luyện định tuyến qua lò.',
    'Forge every request with intent.': 'Rèn từng yêu cầu với chủ đích.',
    'We shape each request like a fresh vessel —':
      'Chúng tôi định hình mỗi yêu cầu như một phôi mới —',
    'steady hands, at 1278°C.': 'bằng đôi tay vững vàng, ở 1278°C.',
    'Since opening: {{months}} {{monthLabel}} {{days}} {{dayLabel}} · {{clock}}':
      'Từ ngày mở cửa: {{months}} {{monthLabel}} {{days}} {{dayLabel}} · {{clock}}',
  },
}

for (const [locale, translations] of Object.entries(
  homepageGlazeTranslations
)) {
  Object.assign(newKeys[locale], translations)
}

const subscriptionAdminTranslations = {
  en: {
    'Cancel selected': 'Cancel selected',
    'Cancel selected subscriptions ({{count}})?':
      'Cancel selected subscriptions ({{count}})?',
    'Cancel subscription of {{name}}': 'Cancel subscription of {{name}}',
    'Cancelling ends these subscriptions immediately and reverts any applicable group upgrade. Historical records are kept. Continue?':
      'Cancelling ends these subscriptions immediately and reverts any applicable group upgrade. Historical records are kept. Continue?',
    'Choose a user and a plan. The grant is free unless you deduct the plan price from the user balance.':
      'Choose a user and a plan. The grant is free unless you deduct the plan price from the user balance.',
    'Confirm cancel': 'Confirm cancel',
    'Grant subscription': 'Grant subscription',
    'Search user by name or ID': 'Search user by name or ID',
    'Select user': 'Select user',
    'Subscriptions cancelled: {{count}}': 'Subscriptions cancelled: {{count}}',
    'Subscriptions not cancelled: {{count}}':
      'Subscriptions not cancelled: {{count}}',
  },
  zh: {
    'Cancel selected': '取消所选订阅',
    'Cancel selected subscriptions ({{count}})?':
      '取消所选的 {{count}} 个订阅？',
    'Cancel subscription of {{name}}': '取消 {{name}} 的订阅',
    'Cancelling ends these subscriptions immediately and reverts any applicable group upgrade. Historical records are kept. Continue?':
      '取消后这些订阅将立即结束，并按规则恢复用户分组。历史记录会保留。是否继续？',
    'Choose a user and a plan. The grant is free unless you deduct the plan price from the user balance.':
      '选择用户和套餐。默认免费发放，勾选扣款后将从用户余额扣除套餐价格。',
    'Confirm cancel': '确认取消',
    'Grant subscription': '发放订阅',
    'Search user by name or ID': '按名称或 ID 搜索用户',
    'Select user': '选择用户',
    'Subscriptions cancelled: {{count}}': '已取消订阅：{{count}}',
    'Subscriptions not cancelled: {{count}}': '未取消的订阅：{{count}}',
  },
  'zh-TW': {
    'Cancel selected': '取消所選訂閱',
    'Cancel selected subscriptions ({{count}})?':
      '取消所選的 {{count}} 個訂閱？',
    'Cancel subscription of {{name}}': '取消 {{name}} 的訂閱',
    'Cancelling ends these subscriptions immediately and reverts any applicable group upgrade. Historical records are kept. Continue?':
      '取消後這些訂閱將立即結束，並按規則恢復使用者群組。歷史記錄會保留。是否繼續？',
    'Choose a user and a plan. The grant is free unless you deduct the plan price from the user balance.':
      '選擇使用者和方案。預設免費發放，勾選扣款後將從使用者餘額扣除方案價格。',
    'Confirm cancel': '確認取消',
    'Grant subscription': '發放訂閱',
    'Search user by name or ID': '依名稱或 ID 搜尋使用者',
    'Select user': '選擇使用者',
    'Subscriptions cancelled: {{count}}': '已取消訂閱：{{count}}',
    'Subscriptions not cancelled: {{count}}': '未取消的訂閱：{{count}}',
  },
  fr: {
    'Cancel selected': 'Annuler la sélection',
    'Cancel selected subscriptions ({{count}})?':
      'Annuler les {{count}} abonnements sélectionnés ?',
    'Cancel subscription of {{name}}': 'Annuler l’abonnement de {{name}}',
    'Cancelling ends these subscriptions immediately and reverts any applicable group upgrade. Historical records are kept. Continue?':
      'L’annulation met fin immédiatement à ces abonnements et rétablit le groupe selon les règles applicables. L’historique est conservé. Continuer ?',
    'Choose a user and a plan. The grant is free unless you deduct the plan price from the user balance.':
      'Choisissez un utilisateur et une offre. L’attribution est gratuite sauf si vous déduisez son prix du solde de l’utilisateur.',
    'Confirm cancel': 'Confirmer l’annulation',
    'Grant subscription': 'Attribuer un abonnement',
    'Search user by name or ID': 'Rechercher par nom ou ID',
    'Select user': 'Choisir un utilisateur',
    'Subscriptions cancelled: {{count}}': 'Abonnements annulés : {{count}}',
    'Subscriptions not cancelled: {{count}}':
      'Abonnements non annulés : {{count}}',
  },
  ja: {
    'Cancel selected': '選択した契約を解約',
    'Cancel selected subscriptions ({{count}})?':
      '選択した{{count}}件の契約を解約しますか？',
    'Cancel subscription of {{name}}': '{{name}}の契約を解約',
    'Cancelling ends these subscriptions immediately and reverts any applicable group upgrade. Historical records are kept. Continue?':
      '解約すると契約が直ちに終了し、該当するグループ昇格が元に戻ります。履歴は保持されます。続行しますか？',
    'Choose a user and a plan. The grant is free unless you deduct the plan price from the user balance.':
      'ユーザーとプランを選択してください。料金をユーザー残高から差し引く場合を除き、無料で付与されます。',
    'Confirm cancel': '解約を確定',
    'Grant subscription': '契約を付与',
    'Search user by name or ID': '名前またはIDでユーザーを検索',
    'Select user': 'ユーザーを選択',
    'Subscriptions cancelled: {{count}}': '解約済みの契約：{{count}}',
    'Subscriptions not cancelled: {{count}}': '解約できなかった契約：{{count}}',
  },
  ru: {
    'Cancel selected': 'Отменить выбранные',
    'Cancel selected subscriptions ({{count}})?':
      'Отменить выбранные подписки ({{count}})?',
    'Cancel subscription of {{name}}': 'Отменить подписку {{name}}',
    'Cancelling ends these subscriptions immediately and reverts any applicable group upgrade. Historical records are kept. Continue?':
      'Отмена немедленно завершит эти подписки и отменит применимое повышение группы. История сохранится. Продолжить?',
    'Choose a user and a plan. The grant is free unless you deduct the plan price from the user balance.':
      'Выберите пользователя и план. Подписка выдаётся бесплатно, если вы не выберете списание стоимости с баланса пользователя.',
    'Confirm cancel': 'Подтвердить отмену',
    'Grant subscription': 'Выдать подписку',
    'Search user by name or ID': 'Найти пользователя по имени или ID',
    'Select user': 'Выберите пользователя',
    'Subscriptions cancelled: {{count}}': 'Отменено подписок: {{count}}',
    'Subscriptions not cancelled: {{count}}': 'Не отменено подписок: {{count}}',
  },
  vi: {
    'Cancel selected': 'Hủy mục đã chọn',
    'Cancel selected subscriptions ({{count}})?':
      'Hủy {{count}} gói đăng ký đã chọn?',
    'Cancel subscription of {{name}}': 'Hủy gói đăng ký của {{name}}',
    'Cancelling ends these subscriptions immediately and reverts any applicable group upgrade. Historical records are kept. Continue?':
      'Việc hủy sẽ kết thúc ngay các gói đăng ký và hoàn nguyên nâng cấp nhóm theo quy định. Lịch sử được giữ lại. Tiếp tục?',
    'Choose a user and a plan. The grant is free unless you deduct the plan price from the user balance.':
      'Chọn người dùng và gói. Việc cấp là miễn phí trừ khi bạn chọn trừ giá gói từ số dư người dùng.',
    'Confirm cancel': 'Xác nhận hủy',
    'Grant subscription': 'Cấp gói đăng ký',
    'Search user by name or ID': 'Tìm người dùng theo tên hoặc ID',
    'Select user': 'Chọn người dùng',
    'Subscriptions cancelled: {{count}}': 'Đã hủy gói đăng ký: {{count}}',
    'Subscriptions not cancelled: {{count}}': 'Chưa hủy gói đăng ký: {{count}}',
  },
}

for (const locale of followUpTranslationLocales) {
  Object.assign(newKeys[locale], subscriptionAdminTranslations[locale])
}

const subscriptionCodeTranslations = {
  en: {
    'Subscription plan': 'Subscription plan',
    'Select a subscription plan': 'Select a subscription plan',
    'Generate codes': 'Generate codes',
    'Redeem-code only': 'Redeem-code only',
    'This plan is available only through redemption codes':
      'This plan is available only through redemption codes',
    'Subscription redeemed successfully': 'Subscription redeemed successfully',
    'Subscription redeemed, plan: {{plan}}, code ID {{id}}':
      'Subscription redeemed, plan: {{plan}}, code ID {{id}}',
    'Invalid redemption code type': 'Invalid redemption code type',
    'Generated in batches of up to 100. Completed batches remain available in create history.':
      'Generated in batches of up to 100. Completed batches remain available in create history.',
  },
  zh: {
    'Subscription plan': '订阅套餐',
    'Select a subscription plan': '选择订阅套餐',
    'Generate codes': '生成兑换码',
    'Redeem-code only': '仅限兑换码兑换',
    'This plan is available only through redemption codes':
      '此套餐仅可通过兑换码获取',
    'Subscription redeemed successfully': '订阅兑换成功',
    'Subscription redeemed, plan: {{plan}}, code ID {{id}}':
      '订阅兑换成功，套餐：{{plan}}，兑换码 ID {{id}}',
    'Invalid redemption code type': '兑换码类型无效',
    'Generated in batches of up to 100. Completed batches remain available in create history.':
      '每批最多生成 100 个，已完成的批次可在创建历史中查看。',
  },
  'zh-TW': {
    'Subscription plan': '訂閱方案',
    'Select a subscription plan': '選擇訂閱方案',
    'Generate codes': '產生兌換碼',
    'Redeem-code only': '僅限兌換碼兌換',
    'This plan is available only through redemption codes':
      '此方案僅可透過兌換碼取得',
    'Subscription redeemed successfully': '訂閱兌換成功',
    'Subscription redeemed, plan: {{plan}}, code ID {{id}}':
      '訂閱兌換成功，方案：{{plan}}，兌換碼 ID {{id}}',
    'Invalid redemption code type': '兌換碼類型無效',
    'Generated in batches of up to 100. Completed batches remain available in create history.':
      '每批最多產生 100 個，已完成的批次可在建立歷史中查看。',
  },
  fr: {
    'Subscription plan': 'Offre d’abonnement',
    'Select a subscription plan': 'Choisir une offre d’abonnement',
    'Generate codes': 'Générer des codes',
    'Redeem-code only': 'Par code uniquement',
    'This plan is available only through redemption codes':
      'Cette offre est disponible uniquement par code',
    'Subscription redeemed successfully': 'Abonnement activé par code',
    'Subscription redeemed, plan: {{plan}}, code ID {{id}}':
      'Abonnement activé, offre : {{plan}}, ID du code {{id}}',
    'Invalid redemption code type': 'Type de code invalide',
    'Generated in batches of up to 100. Completed batches remain available in create history.':
      'Générés par lots de 100 au maximum. Les lots terminés restent disponibles dans l’historique de création.',
  },
  ja: {
    'Subscription plan': 'サブスクリプションプラン',
    'Select a subscription plan': 'サブスクリプションプランを選択',
    'Generate codes': 'コードを生成',
    'Redeem-code only': '引き換えコード専用',
    'This plan is available only through redemption codes':
      'このプランは引き換えコードでのみ利用できます',
    'Subscription redeemed successfully': 'サブスクリプションを引き換えました',
    'Subscription redeemed, plan: {{plan}}, code ID {{id}}':
      'サブスクリプションを引き換えました。プラン：{{plan}}、コード ID {{id}}',
    'Invalid redemption code type': '引き換えコードの種類が無効です',
    'Generated in batches of up to 100. Completed batches remain available in create history.':
      '1 回に最大 100 個ずつ生成します。完了したバッチは作成履歴から確認できます。',
  },
  ru: {
    'Subscription plan': 'План подписки',
    'Select a subscription plan': 'Выберите план подписки',
    'Generate codes': 'Создать коды',
    'Redeem-code only': 'Только по коду',
    'This plan is available only through redemption codes':
      'Этот план доступен только по коду активации',
    'Subscription redeemed successfully': 'Подписка активирована по коду',
    'Subscription redeemed, plan: {{plan}}, code ID {{id}}':
      'Подписка активирована, план: {{plan}}, ID кода {{id}}',
    'Invalid redemption code type': 'Недопустимый тип кода активации',
    'Generated in batches of up to 100. Completed batches remain available in create history.':
      'Коды создаются партиями до 100 штук. Готовые партии доступны в истории создания.',
  },
  vi: {
    'Subscription plan': 'Gói đăng ký',
    'Select a subscription plan': 'Chọn gói đăng ký',
    'Generate codes': 'Tạo mã',
    'Redeem-code only': 'Chỉ nhận qua mã đổi',
    'This plan is available only through redemption codes':
      'Gói này chỉ có thể nhận qua mã đổi',
    'Subscription redeemed successfully': 'Đổi mã đăng ký thành công',
    'Subscription redeemed, plan: {{plan}}, code ID {{id}}':
      'Đã đổi mã đăng ký, gói: {{plan}}, ID mã {{id}}',
    'Invalid redemption code type': 'Loại mã đổi không hợp lệ',
    'Generated in batches of up to 100. Completed batches remain available in create history.':
      'Mỗi đợt tạo tối đa 100 mã. Các đợt đã hoàn tất vẫn có trong lịch sử tạo.',
  },
}

for (const locale of followUpTranslationLocales) {
  Object.assign(newKeys[locale], subscriptionCodeTranslations[locale])
}

// Presentation wording only; API action names and stable allocation IDs stay unchanged.
const keyManagerR35Translations = {
  en: {
    'Add key': 'Add key',
    'Key ID': 'Key ID',
    'This key can use every channel model.':
      'This key can use every channel model.',
    'Key added. Set its user, models and quota below.':
      'Key added. Set its user, models and quota below.',
    'The same credential can be added as separate keys. Each new key starts in the public pool with all channel models.':
      'The same credential can be added as separate keys. Each new key starts in the public pool with all channel models.',
    'Preview and merge equivalent keys': 'Preview and merge equivalent keys',
    'Merged {{merged}} group(s), retired {{retired}} key(s), skipped {{skipped}}.':
      'Merged {{merged}} group(s), retired {{retired}} key(s), skipped {{skipped}}.',
    'No equivalent keys found': 'No equivalent keys found',
    'channel key entries are ambiguous for this edit':
      'The key for this edit is ambiguous; reload and select it by Key ID',
    'Keep key': 'Keep key',
    'Merging keys: {{count}}': 'Merging keys: {{count}}',
    'Equivalent keys are merged into one stable key. Used and lifetime usage are conserved, and keys with live requests or tasks are skipped.':
      'Equivalent keys are merged into one stable key. Used and lifetime usage are conserved, and keys with live requests or tasks are skipped.',
    'Merge equivalent keys': 'Merge equivalent keys',
    'Disable this key before editing its disabled reason.':
      'Disable this key before editing its disabled reason.',
    'Key allocation has active requests or tasks':
      'Key has active requests or tasks',
    'Invalid channel key allocation ID': 'Invalid channel key ID',
    'channel key allocation not found': 'Channel key not found',
    'channel key allocation revision is stale': 'Channel key revision is stale',
    'channel allocation budgets are not activated':
      'Channel key budgets are not activated',
    'channel allocation schema is unavailable':
      'Channel key storage is unavailable',
    'managed credential allocations must be unique':
      'Managed credential keys must be unique',
  },
  zh: {
    'Add key': '添加密钥',
    'Key ID': '密钥 ID',
    'This key can use every channel model.': '此密钥可以使用渠道的全部模型。',
    'Key added. Set its user, models and quota below.':
      '已添加密钥，请在下方设置用户、模型及额度。',
    'The same credential can be added as separate keys. Each new key starts in the public pool with all channel models.':
      '同一凭据可添加为多个独立密钥。新密钥默认位于公共池，可使用渠道的所有模型。',
    'Preview and merge equivalent keys': '预览并合并等价密钥',
    'Merged {{merged}} group(s), retired {{retired}} key(s), skipped {{skipped}}.':
      '已合并 {{merged}} 组，移除 {{retired}} 个密钥，跳过 {{skipped}} 个。',
    'No equivalent keys found': '未找到等价密钥',
    'channel key entries are ambiguous for this edit':
      '无法确定要编辑的密钥，请刷新后按密钥 ID 操作',
    'Keep key': '保留密钥',
    'Merging keys: {{count}}': '将合并 {{count}} 个密钥',
    'Equivalent keys are merged into one stable key. Used and lifetime usage are conserved, and keys with live requests or tasks are skipped.':
      '等价密钥将合并为一个保留原有 ID 的密钥，保留已用及累计用量，并跳过仍有请求或任务的密钥。',
    'Merge equivalent keys': '合并等价密钥',
    'Disable this key before editing its disabled reason.':
      '禁用此密钥后可编辑禁用原因。',
    'Key allocation has active requests or tasks': '密钥仍有进行中的请求或任务',
    'Invalid channel key allocation ID': '渠道密钥 ID 无效',
    'channel key allocation not found': '渠道密钥不存在',
    'channel key allocation revision is stale': '渠道密钥版本已过期',
    'channel allocation budgets are not activated': '渠道密钥额度尚未启用',
    'channel allocation schema is unavailable': '渠道密钥存储不可用',
    'managed credential allocations must be unique': '托管凭据密钥不能重复',
  },
  'zh-TW': {
    'Add key': '新增金鑰',
    'Key ID': '金鑰 ID',
    'This key can use every channel model.': '此金鑰可以使用通道的全部模型。',
    'Key added. Set its user, models and quota below.':
      '已新增金鑰，請於下方設定使用者、模型及額度。',
    'The same credential can be added as separate keys. Each new key starts in the public pool with all channel models.':
      '同一憑證可新增為多個獨立金鑰。新金鑰預設位於共用池，可使用通道的所有模型。',
    'Preview and merge equivalent keys': '預覽並合併等價金鑰',
    'Merged {{merged}} group(s), retired {{retired}} key(s), skipped {{skipped}}.':
      '已合併 {{merged}} 組，移除 {{retired}} 個金鑰，略過 {{skipped}} 個。',
    'No equivalent keys found': '找不到等價金鑰',
    'channel key entries are ambiguous for this edit':
      '無法確定要編輯的金鑰，請重新載入後按金鑰 ID 操作',
    'Keep key': '保留金鑰',
    'Merging keys: {{count}}': '將合併 {{count}} 個金鑰',
    'Equivalent keys are merged into one stable key. Used and lifetime usage are conserved, and keys with live requests or tasks are skipped.':
      '等價金鑰將合併為一個保留原有 ID 的金鑰，保留已用及累計用量，並略過仍有請求或任務的金鑰。',
    'Merge equivalent keys': '合併等價金鑰',
    'Disable this key before editing its disabled reason.':
      '停用此金鑰後可編輯停用原因。',
    'Key allocation has active requests or tasks': '金鑰仍有進行中的請求或任務',
    'Invalid channel key allocation ID': '通道金鑰 ID 無效',
    'channel key allocation not found': '通道金鑰不存在',
    'channel key allocation revision is stale': '通道金鑰版本已過期',
    'channel allocation budgets are not activated': '通道金鑰額度尚未啟用',
    'channel allocation schema is unavailable': '通道金鑰儲存空間無法使用',
    'managed credential allocations must be unique': '受管憑證金鑰不可重複',
  },
  fr: {
    'Add key': 'Ajouter une clé',
    'Key ID': 'ID de clé',
    'This key can use every channel model.':
      'Cette clé peut utiliser tous les modèles du canal.',
    'Key added. Set its user, models and quota below.':
      'Clé ajoutée. Définissez son utilisateur, ses modèles et son quota ci-dessous.',
    'The same credential can be added as separate keys. Each new key starts in the public pool with all channel models.':
      'Un même identifiant peut être ajouté comme plusieurs clés distinctes. Chaque nouvelle clé rejoint le pool public avec tous les modèles du canal.',
    'Preview and merge equivalent keys':
      'Prévisualiser et fusionner les clés équivalentes',
    'Merged {{merged}} group(s), retired {{retired}} key(s), skipped {{skipped}}.':
      '{{merged}} groupe(s) fusionné(s), {{retired}} clé(s) retirée(s), {{skipped}} ignorée(s).',
    'No equivalent keys found': 'Aucune clé équivalente trouvée',
    'channel key entries are ambiguous for this edit':
      'La clé à modifier est ambiguë ; rechargez et sélectionnez-la par son ID',
    'Keep key': 'Conserver la clé',
    'Merging keys: {{count}}': 'Clés à fusionner : {{count}}',
    'Equivalent keys are merged into one stable key. Used and lifetime usage are conserved, and keys with live requests or tasks are skipped.':
      'Les clés équivalentes sont fusionnées en une clé conservant son ID. Les usages courant et cumulé sont préservés. Les clés avec des requêtes ou tâches en cours sont ignorées.',
    'Merge equivalent keys': 'Fusionner les clés équivalentes',
    'Disable this key before editing its disabled reason.':
      'Désactivez cette clé avant de modifier sa raison de désactivation.',
    'Key allocation has active requests or tasks':
      'La clé a des requêtes ou tâches en cours',
    'Invalid channel key allocation ID': 'ID de clé du canal invalide',
    'channel key allocation not found': 'Clé du canal introuvable',
    'channel key allocation revision is stale':
      'La révision de la clé du canal est obsolète',
    'channel allocation budgets are not activated':
      'Les quotas des clés du canal ne sont pas activés',
    'channel allocation schema is unavailable':
      'Le stockage des clés du canal est indisponible',
    'managed credential allocations must be unique':
      'Les clés à identifiants gérés doivent être uniques',
  },
  ja: {
    'Add key': 'キーを追加',
    'Key ID': 'キー ID',
    'This key can use every channel model.':
      'このキーはチャネルのすべてのモデルを使用できます。',
    'Key added. Set its user, models and quota below.':
      'キーを追加しました。以下でユーザー、モデル、上限を設定してください。',
    'The same credential can be added as separate keys. Each new key starts in the public pool with all channel models.':
      '同じ認証情報を複数の独立したキーとして追加できます。新しいキーは公開プールに入り、チャネルのすべてのモデルを使用できます。',
    'Preview and merge equivalent keys': '同等のキーを確認して統合',
    'Merged {{merged}} group(s), retired {{retired}} key(s), skipped {{skipped}}.':
      '{{merged}} グループを統合し、{{retired}} 個のキーを削除、{{skipped}} 個をスキップしました。',
    'No equivalent keys found': '同等のキーが見つかりません',
    'channel key entries are ambiguous for this edit':
      '編集対象のキーを特定できません。再読み込みしてキー ID で選択してください',
    'Keep key': '残すキー',
    'Merging keys: {{count}}': '統合対象のキー：{{count}} 個',
    'Equivalent keys are merged into one stable key. Used and lifetime usage are conserved, and keys with live requests or tasks are skipped.':
      '同等のキーを元の ID を保つ 1 つのキーに統合します。使用済み量と累計使用量は保持し、実行中のリクエストやタスクがあるキーはスキップします。',
    'Merge equivalent keys': '同等のキーを統合',
    'Disable this key before editing its disabled reason.':
      '無効化の理由を編集するには、このキーを無効にしてください。',
    'Key allocation has active requests or tasks':
      'キーに実行中のリクエストまたはタスクがあります',
    'Invalid channel key allocation ID': 'チャネルキー ID が無効です',
    'channel key allocation not found': 'チャネルキーが見つかりません',
    'channel key allocation revision is stale':
      'チャネルキーのリビジョンが古くなっています',
    'channel allocation budgets are not activated':
      'チャネルキーの上限管理が有効になっていません',
    'channel allocation schema is unavailable':
      'チャネルキーの保存先を利用できません',
    'managed credential allocations must be unique':
      '管理対象の認証情報キーは重複できません',
  },
  ru: {
    'Add key': 'Добавить ключ',
    'Key ID': 'ID ключа',
    'This key can use every channel model.':
      'Этот ключ может использовать все модели канала.',
    'Key added. Set its user, models and quota below.':
      'Ключ добавлен. Ниже задайте пользователя, модели и лимит.',
    'The same credential can be added as separate keys. Each new key starts in the public pool with all channel models.':
      'Одни учётные данные можно добавить как отдельные ключи. Каждый новый ключ попадает в общий пул со всеми моделями канала.',
    'Preview and merge equivalent keys':
      'Просмотреть и объединить эквивалентные ключи',
    'Merged {{merged}} group(s), retired {{retired}} key(s), skipped {{skipped}}.':
      'Объединено групп: {{merged}}, удалено ключей: {{retired}}, пропущено: {{skipped}}.',
    'No equivalent keys found': 'Эквивалентные ключи не найдены',
    'channel key entries are ambiguous for this edit':
      'Невозможно определить ключ для изменения; обновите список и выберите ключ по ID',
    'Keep key': 'Сохранить ключ',
    'Merging keys: {{count}}': 'Ключей к объединению: {{count}}',
    'Equivalent keys are merged into one stable key. Used and lifetime usage are conserved, and keys with live requests or tasks are skipped.':
      'Эквивалентные ключи объединяются в один с сохранением его ID. Текущее и суммарное использование сохраняется, ключи с активными запросами или задачами пропускаются.',
    'Merge equivalent keys': 'Объединить эквивалентные ключи',
    'Disable this key before editing its disabled reason.':
      'Отключите этот ключ перед изменением причины отключения.',
    'Key allocation has active requests or tasks':
      'У ключа есть активные запросы или задачи',
    'Invalid channel key allocation ID': 'Недопустимый ID ключа канала',
    'channel key allocation not found': 'Ключ канала не найден',
    'channel key allocation revision is stale': 'Версия ключа канала устарела',
    'channel allocation budgets are not activated':
      'Лимиты ключей канала не активированы',
    'channel allocation schema is unavailable':
      'Хранилище ключей канала недоступно',
    'managed credential allocations must be unique':
      'Ключи управляемых учётных данных должны быть уникальными',
  },
  vi: {
    'Add key': 'Thêm khóa',
    'Key ID': 'ID khóa',
    'This key can use every channel model.':
      'Khóa này có thể dùng mọi mô hình của kênh.',
    'Key added. Set its user, models and quota below.':
      'Đã thêm khóa. Đặt người dùng, mô hình và hạn mức bên dưới.',
    'The same credential can be added as separate keys. Each new key starts in the public pool with all channel models.':
      'Có thể thêm cùng một thông tin xác thực thành các khóa riêng. Mỗi khóa mới thuộc nhóm chung và dùng được mọi mô hình của kênh.',
    'Preview and merge equivalent keys':
      'Xem trước và gộp các khóa tương đương',
    'Merged {{merged}} group(s), retired {{retired}} key(s), skipped {{skipped}}.':
      'Đã gộp {{merged}} nhóm, loại bỏ {{retired}} khóa, bỏ qua {{skipped}} khóa.',
    'No equivalent keys found': 'Không tìm thấy khóa tương đương',
    'channel key entries are ambiguous for this edit':
      'Không xác định được khóa cần sửa; hãy tải lại và chọn theo ID khóa',
    'Keep key': 'Giữ khóa',
    'Merging keys: {{count}}': 'Số khóa sẽ gộp: {{count}}',
    'Equivalent keys are merged into one stable key. Used and lifetime usage are conserved, and keys with live requests or tasks are skipped.':
      'Các khóa tương đương được gộp thành một khóa giữ nguyên ID. Mức dùng hiện tại và tích lũy được giữ lại; các khóa có yêu cầu hoặc tác vụ đang chạy sẽ được bỏ qua.',
    'Merge equivalent keys': 'Gộp các khóa tương đương',
    'Disable this key before editing its disabled reason.':
      'Tắt khóa này trước khi chỉnh sửa lý do vô hiệu hóa.',
    'Key allocation has active requests or tasks':
      'Khóa có yêu cầu hoặc tác vụ đang chạy',
    'Invalid channel key allocation ID': 'ID khóa kênh không hợp lệ',
    'channel key allocation not found': 'Không tìm thấy khóa kênh',
    'channel key allocation revision is stale': 'Phiên bản khóa kênh đã cũ',
    'channel allocation budgets are not activated':
      'Hạn mức khóa kênh chưa được kích hoạt',
    'channel allocation schema is unavailable':
      'Không thể truy cập nơi lưu khóa kênh',
    'managed credential allocations must be unique':
      'Khóa thông tin xác thực được quản lý phải là duy nhất',
  },
}

const channel429AvoidTranslations = {
  en: {
    'Avoid after 429': 'Avoid after 429',
    'Upstream 429 threshold': 'Upstream 429 threshold',
    '429 cooldown (seconds)': '429 cooldown (seconds)',
    'Only upstream HTTP 429 responses count. Gateway capacity saturation does not count.':
      'Only upstream HTTP 429 responses count. Gateway capacity saturation does not count.',
    'Shared Redis coordinates cooldowns across nodes. Without Redis, cooldowns apply to this process. If every eligible channel is cooling, routing probes the earliest expiry. Fixed and strict routes keep their channel.':
      'Shared Redis coordinates cooldowns across nodes. Without Redis, cooldowns apply to this process. If every eligible channel is cooling, routing probes the earliest expiry. Fixed and strict routes keep their channel.',
    'Upstream 429 threshold must be 1 or 2':
      'Upstream 429 threshold must be 1 or 2',
    '429 cooldown must be an integer between 1 and 86400 seconds':
      '429 cooldown must be an integer between 1 and 86400 seconds',
    'Skipped a channel cooling down after upstream 429':
      'Skipped a channel cooling down after upstream 429',
    'All channels cooling: probe the earliest expiry':
      'All channels cooling: probe the earliest expiry',
    'Fixed channel overrides upstream 429 cooldown':
      'Fixed channel overrides upstream 429 cooldown',
    'Recorded upstream 429 for channel cooldown':
      'Recorded upstream 429 for channel cooldown',
    '429 cooldown: {{count}}/{{threshold}} observations · {{seconds}} seconds · {{store}}':
      '429 cooldown: {{count}}/{{threshold}} observations · {{seconds}} seconds · {{store}}',
    'Cooldown ends at {{time}}': 'Cooldown ends at {{time}}',
    'This process': 'This process',
    'avoid_after_429_threshold must be 1 or 2':
      'Upstream 429 threshold must be 1 or 2',
    'avoid_after_429_cooldown_seconds must be an integer between 1 and 86400':
      '429 cooldown must be an integer between 1 and 86400 seconds',
  },
  zh: {
    'Avoid after 429': '429 后避开渠道',
    'Upstream 429 threshold': '上游 429 次数阈值',
    '429 cooldown (seconds)': '429 冷却时间（秒）',
    'Only upstream HTTP 429 responses count. Gateway capacity saturation does not count.':
      '仅统计上游 HTTP 429 响应，网关自身并发容量饱和不计入。',
    'Shared Redis coordinates cooldowns across nodes. Without Redis, cooldowns apply to this process. If every eligible channel is cooling, routing probes the earliest expiry. Fixed and strict routes keep their channel.':
      '共享 Redis 在节点间协调冷却状态；未启用 Redis 时仅对当前进程生效。所有可用渠道都在冷却时，尝试最早到期的渠道。固定渠道和严格会话仍使用原渠道。',
    'Upstream 429 threshold must be 1 or 2': '上游 429 次数阈值必须为 1 或 2',
    '429 cooldown must be an integer between 1 and 86400 seconds':
      '429 冷却时间必须为 1 到 86400 秒的整数',
    'Skipped a channel cooling down after upstream 429':
      '已避开上游 429 后冷却中的渠道',
    'All channels cooling: probe the earliest expiry':
      '所有渠道都在冷却：尝试最早到期的渠道',
    'Fixed channel overrides upstream 429 cooldown':
      '固定渠道规则优先于上游 429 冷却',
    'Recorded upstream 429 for channel cooldown':
      '已记录用于渠道冷却的上游 429',
    '429 cooldown: {{count}}/{{threshold}} observations · {{seconds}} seconds · {{store}}':
      '429 冷却：已记录 {{count}}/{{threshold}} 次 · {{seconds}} 秒 · {{store}}',
    'Cooldown ends at {{time}}': '冷却结束时间：{{time}}',
    'This process': '当前进程',
    'avoid_after_429_threshold must be 1 or 2':
      '上游 429 次数阈值必须为 1 或 2',
    'avoid_after_429_cooldown_seconds must be an integer between 1 and 86400':
      '429 冷却时间必须为 1 到 86400 秒的整数',
  },
  'zh-TW': {
    'Avoid after 429': '429 後避開通道',
    'Upstream 429 threshold': '上游 429 次數門檻',
    '429 cooldown (seconds)': '429 冷卻時間（秒）',
    'Only upstream HTTP 429 responses count. Gateway capacity saturation does not count.':
      '僅統計上游 HTTP 429 回應，閘道自身並行容量飽和不計入。',
    'Shared Redis coordinates cooldowns across nodes. Without Redis, cooldowns apply to this process. If every eligible channel is cooling, routing probes the earliest expiry. Fixed and strict routes keep their channel.':
      '共用 Redis 在節點間協調冷卻狀態；未啟用 Redis 時僅對目前程序生效。所有可用通道都在冷卻時，嘗試最早到期的通道。固定通道與嚴格工作階段仍使用原通道。',
    'Upstream 429 threshold must be 1 or 2': '上游 429 次數門檻必須為 1 或 2',
    '429 cooldown must be an integer between 1 and 86400 seconds':
      '429 冷卻時間必須為 1 到 86400 秒的整數',
    'Skipped a channel cooling down after upstream 429':
      '已避開上游 429 後冷卻中的通道',
    'All channels cooling: probe the earliest expiry':
      '所有通道都在冷卻：嘗試最早到期的通道',
    'Fixed channel overrides upstream 429 cooldown':
      '固定通道規則優先於上游 429 冷卻',
    'Recorded upstream 429 for channel cooldown':
      '已記錄用於通道冷卻的上游 429',
    '429 cooldown: {{count}}/{{threshold}} observations · {{seconds}} seconds · {{store}}':
      '429 冷卻：已記錄 {{count}}/{{threshold}} 次 · {{seconds}} 秒 · {{store}}',
    'Cooldown ends at {{time}}': '冷卻結束時間：{{time}}',
    'This process': '目前程序',
    'avoid_after_429_threshold must be 1 or 2':
      '上游 429 次數門檻必須為 1 或 2',
    'avoid_after_429_cooldown_seconds must be an integer between 1 and 86400':
      '429 冷卻時間必須為 1 到 86400 秒的整數',
  },
  fr: {
    'Avoid after 429': 'Éviter après une erreur 429',
    'Upstream 429 threshold': 'Seuil de réponses 429 en amont',
    '429 cooldown (seconds)': 'Délai après 429 (secondes)',
    'Only upstream HTTP 429 responses count. Gateway capacity saturation does not count.':
      'Seules les réponses HTTP 429 en amont comptent. La saturation de capacité de la passerelle ne compte pas.',
    'Shared Redis coordinates cooldowns across nodes. Without Redis, cooldowns apply to this process. If every eligible channel is cooling, routing probes the earliest expiry. Fixed and strict routes keep their channel.':
      'Redis partagé coordonne les délais entre les nœuds. Sans Redis, ils sont propres à ce processus. Si tous les canaux admissibles attendent, le routage essaie celui dont le délai expire en premier. Les routes fixes et strictes conservent leur canal.',
    'Upstream 429 threshold must be 1 or 2':
      'Le seuil de réponses 429 en amont doit être 1 ou 2',
    '429 cooldown must be an integer between 1 and 86400 seconds':
      'Le délai après 429 doit être un entier entre 1 et 86400 secondes',
    'Skipped a channel cooling down after upstream 429':
      'Canal en attente après une réponse 429 en amont ignoré',
    'All channels cooling: probe the earliest expiry':
      'Tous les canaux attendent : essai du premier délai expirant',
    'Fixed channel overrides upstream 429 cooldown':
      'Le canal fixe prime sur le délai après 429 en amont',
    'Recorded upstream 429 for channel cooldown':
      'Réponse 429 en amont enregistrée pour le délai du canal',
    '429 cooldown: {{count}}/{{threshold}} observations · {{seconds}} seconds · {{store}}':
      'Délai après 429 : {{count}}/{{threshold}} observations · {{seconds}} secondes · {{store}}',
    'Cooldown ends at {{time}}': 'Fin du délai : {{time}}',
    'This process': 'Ce processus',
    'avoid_after_429_threshold must be 1 or 2':
      'Le seuil de réponses 429 en amont doit être 1 ou 2',
    'avoid_after_429_cooldown_seconds must be an integer between 1 and 86400':
      'Le délai après 429 doit être un entier entre 1 et 86400 secondes',
  },
  ja: {
    'Avoid after 429': '429 応答後にチャネルを回避',
    'Upstream 429 threshold': '上流 429 応答の回数しきい値',
    '429 cooldown (seconds)': '429 クールダウン（秒）',
    'Only upstream HTTP 429 responses count. Gateway capacity saturation does not count.':
      '上流の HTTP 429 応答のみを数えます。ゲートウェイ自体の同時実行容量の飽和は数えません。',
    'Shared Redis coordinates cooldowns across nodes. Without Redis, cooldowns apply to this process. If every eligible channel is cooling, routing probes the earliest expiry. Fixed and strict routes keep their channel.':
      '共有 Redis がノード間のクールダウンを管理します。Redis がなければ、このプロセス内のみで有効です。利用可能なチャネルがすべてクールダウン中の場合、終了時刻が最も早いチャネルを試します。固定ルートと厳密なセッションは元のチャネルを維持します。',
    'Upstream 429 threshold must be 1 or 2':
      '上流 429 応答の回数しきい値は 1 または 2 にしてください',
    '429 cooldown must be an integer between 1 and 86400 seconds':
      '429 クールダウンは 1～86400 秒の整数にしてください',
    'Skipped a channel cooling down after upstream 429':
      '上流 429 応答後のクールダウン中のチャネルを回避しました',
    'All channels cooling: probe the earliest expiry':
      '全チャネルがクールダウン中：最も早く終了するチャネルを試行',
    'Fixed channel overrides upstream 429 cooldown':
      '固定チャネルを上流 429 クールダウンより優先',
    'Recorded upstream 429 for channel cooldown':
      'チャネルのクールダウン用に上流 429 応答を記録しました',
    '429 cooldown: {{count}}/{{threshold}} observations · {{seconds}} seconds · {{store}}':
      '429 クールダウン：{{count}}/{{threshold}} 回を記録 · {{seconds}} 秒 · {{store}}',
    'Cooldown ends at {{time}}': 'クールダウン終了時刻：{{time}}',
    'This process': 'このプロセス',
    'avoid_after_429_threshold must be 1 or 2':
      '上流 429 応答の回数しきい値は 1 または 2 にしてください',
    'avoid_after_429_cooldown_seconds must be an integer between 1 and 86400':
      '429 クールダウンは 1～86400 秒の整数にしてください',
  },
  ru: {
    'Avoid after 429': 'Обходить канал после 429',
    'Upstream 429 threshold': 'Порог ответов 429 провайдера',
    '429 cooldown (seconds)': 'Пауза после 429 (секунды)',
    'Only upstream HTTP 429 responses count. Gateway capacity saturation does not count.':
      'Учитываются только HTTP-ответы 429 провайдера. Нехватка пропускной способности шлюза не учитывается.',
    'Shared Redis coordinates cooldowns across nodes. Without Redis, cooldowns apply to this process. If every eligible channel is cooling, routing probes the earliest expiry. Fixed and strict routes keep their channel.':
      'Общий Redis согласует паузы между узлами. Без Redis они действуют только в этом процессе. Если все подходящие каналы на паузе, проверяется канал с ближайшим окончанием паузы. Фиксированные и строгие маршруты сохраняют свой канал.',
    'Upstream 429 threshold must be 1 or 2':
      'Порог ответов 429 провайдера должен быть равен 1 или 2',
    '429 cooldown must be an integer between 1 and 86400 seconds':
      'Пауза после 429 должна быть целым числом от 1 до 86400 секунд',
    'Skipped a channel cooling down after upstream 429':
      'Пропущен канал на паузе после ответа 429 провайдера',
    'All channels cooling: probe the earliest expiry':
      'Все каналы на паузе: проверка ближайшего к возобновлению',
    'Fixed channel overrides upstream 429 cooldown':
      'Фиксированный канал имеет приоритет над паузой после 429',
    'Recorded upstream 429 for channel cooldown':
      'Ответ 429 провайдера учтён для паузы канала',
    '429 cooldown: {{count}}/{{threshold}} observations · {{seconds}} seconds · {{store}}':
      'Пауза после 429: {{count}}/{{threshold}} ответов · {{seconds}} секунд · {{store}}',
    'Cooldown ends at {{time}}': 'Пауза закончится в {{time}}',
    'This process': 'Этот процесс',
    'avoid_after_429_threshold must be 1 or 2':
      'Порог ответов 429 провайдера должен быть равен 1 или 2',
    'avoid_after_429_cooldown_seconds must be an integer between 1 and 86400':
      'Пауза после 429 должна быть целым числом от 1 до 86400 секунд',
  },
  vi: {
    'Avoid after 429': 'Tránh kênh sau lỗi 429',
    'Upstream 429 threshold': 'Ngưỡng phản hồi 429 từ thượng nguồn',
    '429 cooldown (seconds)': 'Thời gian chờ sau 429 (giây)',
    'Only upstream HTTP 429 responses count. Gateway capacity saturation does not count.':
      'Chỉ tính phản hồi HTTP 429 từ thượng nguồn. Không tính tình trạng hết công suất đồng thời của cổng.',
    'Shared Redis coordinates cooldowns across nodes. Without Redis, cooldowns apply to this process. If every eligible channel is cooling, routing probes the earliest expiry. Fixed and strict routes keep their channel.':
      'Redis dùng chung phối hợp thời gian chờ giữa các nút. Không có Redis, thời gian chờ chỉ áp dụng trong tiến trình này. Khi mọi kênh đủ điều kiện đều đang chờ, hệ thống thử kênh hết hạn sớm nhất. Tuyến cố định và phiên nghiêm ngặt vẫn giữ nguyên kênh.',
    'Upstream 429 threshold must be 1 or 2':
      'Ngưỡng phản hồi 429 từ thượng nguồn phải là 1 hoặc 2',
    '429 cooldown must be an integer between 1 and 86400 seconds':
      'Thời gian chờ sau 429 phải là số nguyên từ 1 đến 86400 giây',
    'Skipped a channel cooling down after upstream 429':
      'Đã bỏ qua kênh đang chờ sau phản hồi 429 từ thượng nguồn',
    'All channels cooling: probe the earliest expiry':
      'Mọi kênh đang chờ: thử kênh hết hạn sớm nhất',
    'Fixed channel overrides upstream 429 cooldown':
      'Kênh cố định được ưu tiên hơn thời gian chờ sau 429',
    'Recorded upstream 429 for channel cooldown':
      'Đã ghi nhận phản hồi 429 để tính thời gian chờ của kênh',
    '429 cooldown: {{count}}/{{threshold}} observations · {{seconds}} seconds · {{store}}':
      'Chờ sau 429: {{count}}/{{threshold}} lần ghi nhận · {{seconds}} giây · {{store}}',
    'Cooldown ends at {{time}}': 'Kết thúc thời gian chờ lúc {{time}}',
    'This process': 'Tiến trình này',
    'avoid_after_429_threshold must be 1 or 2':
      'Ngưỡng phản hồi 429 từ thượng nguồn phải là 1 hoặc 2',
    'avoid_after_429_cooldown_seconds must be an integer between 1 and 86400':
      'Thời gian chờ sau 429 phải là số nguyên từ 1 đến 86400 giây',
  },
}

const channelProbeTranslations = {
  en: {
    'No health probes': 'No health probes',
    'Skip automatic and all-channel health tests and hide connection test actions':
      'Skip automatic and all-channel health tests and hide connection test actions',
  },
  zh: {
    'No health probes': '禁止测活',
    'Skip automatic and all-channel health tests and hide connection test actions':
      '跳过自动测活和全部渠道测试，并隐藏测试连接入口',
  },
  'zh-TW': {
    'No health probes': '禁止測活',
    'Skip automatic and all-channel health tests and hide connection test actions':
      '略過自動測活與全部渠道測試，並隱藏測試連線入口',
  },
  fr: {
    'No health probes': 'Désactiver les sondes de santé',
    'Skip automatic and all-channel health tests and hide connection test actions':
      'Ignorer les tests de santé automatiques et globaux et masquer les actions de test de connexion',
  },
  ja: {
    'No health probes': 'ヘルスチェックを禁止',
    'Skip automatic and all-channel health tests and hide connection test actions':
      '自動・全チャネルのヘルスチェックをスキップし、接続テストの操作を非表示にします',
  },
  ru: {
    'No health probes': 'Отключить проверки работоспособности',
    'Skip automatic and all-channel health tests and hide connection test actions':
      'Пропускать автоматические и общие проверки работоспособности и скрывать действия проверки подключения',
  },
  vi: {
    'No health probes': 'Tắt kiểm tra hoạt động',
    'Skip automatic and all-channel health tests and hide connection test actions':
      'Bỏ qua kiểm tra hoạt động tự động và toàn bộ kênh, đồng thời ẩn các thao tác kiểm tra kết nối',
  },
}

const modelListJsonTranslations = {
  en: {
    Picker: 'Picker',
    'Models must be a JSON array of unique non-empty strings':
      'Models must be a JSON array of unique non-empty strings',
    'Model names must not contain commas':
      'Model names must not contain commas',
  },
  zh: {
    Picker: '模型选择器',
    'Models must be a JSON array of unique non-empty strings':
      '模型须为 JSON 数组，且包含不重复的非空字符串',
    'Model names must not contain commas': '模型名称不能包含逗号',
  },
  'zh-TW': {
    Picker: '模型選擇器',
    'Models must be a JSON array of unique non-empty strings':
      '模型須為 JSON 陣列，且包含不重複的非空字串',
    'Model names must not contain commas': '模型名稱不能包含逗號',
  },
  fr: {
    Picker: 'Sélecteur',
    'Models must be a JSON array of unique non-empty strings':
      'Les modèles doivent être un tableau JSON de chaînes uniques et non vides',
    'Model names must not contain commas':
      'Les noms de modèles ne doivent pas contenir de virgules',
  },
  ja: {
    Picker: 'モデル選択',
    'Models must be a JSON array of unique non-empty strings':
      'モデルは、空でない文字列を重複なく含む JSON 配列にしてください',
    'Model names must not contain commas': 'モデル名にカンマは使用できません',
  },
  ru: {
    Picker: 'Выбор моделей',
    'Models must be a JSON array of unique non-empty strings':
      'Модели должны быть JSON-массивом уникальных непустых строк',
    'Model names must not contain commas':
      'Названия моделей не должны содержать запятые',
  },
  vi: {
    Picker: 'Bộ chọn mô hình',
    'Models must be a JSON array of unique non-empty strings':
      'Mô hình phải là mảng JSON gồm các chuỗi không rỗng và không trùng lặp',
    'Model names must not contain commas':
      'Tên mô hình không được chứa dấu phẩy',
  },
}

const overviewSummaryTranslations = {
  en: {
    'Site-wide': 'Site-wide',
    'Site-wide (observed)': 'Site-wide (observed)',
    '{{total}} · {{share}} share': '{{total}} · {{share}} share',
    'Request Count': 'Request Count',
    Routes: 'Routes',
  },
  zh: {
    'Site-wide': '全站',
    'Site-wide (observed)': '全站（已记录）',
    '{{total}} · {{share}} share': '{{total}} · 占比 {{share}}',
    'Request Count': '请求计数',
    Routes: '路由',
  },
  'zh-TW': {
    'Site-wide': '全站',
    'Site-wide (observed)': '全站（已記錄）',
    '{{total}} · {{share}} share': '{{total}} · 佔比 {{share}}',
    'Request Count': '請求計數',
    Routes: '路由',
  },
  fr: {
    'Site-wide': 'Tout le site',
    'Site-wide (observed)': 'Tout le site (observé)',
    '{{total}} · {{share}} share': '{{total}} · part {{share}}',
    'Request Count': 'Nombre de requêtes',
    Routes: 'Routes',
  },
  ja: {
    'Site-wide': 'サイト全体',
    'Site-wide (observed)': 'サイト全体（観測値）',
    '{{total}} · {{share}} share': '{{total}} · 割合 {{share}}',
    'Request Count': 'リクエスト数',
    Routes: 'ルート',
  },
  ru: {
    'Site-wide': 'Весь сайт',
    'Site-wide (observed)': 'Весь сайт (учтено)',
    '{{total}} · {{share}} share': '{{total}} · доля {{share}}',
    'Request Count': 'Количество запросов',
    Routes: 'Маршруты',
  },
  vi: {
    'Site-wide': 'Toàn hệ thống',
    'Site-wide (observed)': 'Toàn hệ thống (đã ghi nhận)',
    '{{total}} · {{share}} share': '{{total}} · tỷ lệ {{share}}',
    'Request Count': 'Số yêu cầu',
    Routes: 'Tuyến',
  },
}

for (const locale of followUpTranslationLocales) {
  Object.assign(newKeys[locale], keyManagerR35Translations[locale])
  Object.assign(newKeys[locale], channel429AvoidTranslations[locale])
  Object.assign(newKeys[locale], channelProbeTranslations[locale])
  Object.assign(newKeys[locale], modelListJsonTranslations[locale])
  Object.assign(newKeys[locale], overviewSummaryTranslations[locale])
}

const fingerprintReplyTranslations = {
  en: {
    'Paste reply': 'Paste reply',
    'Score reply': 'Score reply',
    Reply: 'Reply',
    'Manually entered': 'Manually entered',
    'Score this reply locally without sending a paid request.':
      'Score this reply locally without sending a paid request.',
    'Top match': 'Top match',
    'Show fewer matches': 'Show fewer matches',
    'Show all {{count}} matches': 'Show all {{count}} matches',
    'Confidence unavailable': 'Confidence unavailable',
    'fingerprint evidence changed, reload and retry':
      'fingerprint evidence changed, reload and retry',
  },
  zh: {
    'Paste reply': '粘贴回复',
    'Score reply': '评分',
    Reply: '回复',
    'Manually entered': '手动输入',
    'Score this reply locally without sending a paid request.':
      '在本地对这段回复评分，不发送付费请求。',
    'Top match': '最佳匹配',
    'Show fewer matches': '收起候选',
    'Show all {{count}} matches': '显示全部 {{count}} 个候选',
    'Confidence unavailable': '暂无置信度',
    'fingerprint evidence changed, reload and retry':
      '指纹样本已更改，请刷新后重试',
  },
  'zh-TW': {
    'Paste reply': '貼上回覆',
    'Score reply': '評分',
    Reply: '回覆',
    'Manually entered': '手動輸入',
    'Score this reply locally without sending a paid request.':
      '在本機對這段回覆評分，不傳送付費請求。',
    'Top match': '最佳匹配',
    'Show fewer matches': '收合候選',
    'Show all {{count}} matches': '顯示全部 {{count}} 個候選',
    'Confidence unavailable': '暫無信賴度',
    'fingerprint evidence changed, reload and retry':
      '指紋樣本已變更，請重新整理後重試',
  },
  fr: {
    'Paste reply': 'Coller une réponse',
    'Score reply': 'Évaluer',
    Reply: 'Réponse',
    'Manually entered': 'Saisie manuelle',
    'Score this reply locally without sending a paid request.':
      'Évaluez cette réponse localement sans envoyer de requête payante.',
    'Top match': 'Meilleure correspondance',
    'Show fewer matches': 'Réduire la liste',
    'Show all {{count}} matches': 'Afficher les {{count}} correspondances',
    'Confidence unavailable': 'Confiance indisponible',
    'fingerprint evidence changed, reload and retry':
      'Les échantillons ont changé. Actualisez et réessayez',
  },
  ja: {
    'Paste reply': '返信を貼り付け',
    'Score reply': '採点',
    Reply: '返信',
    'Manually entered': '手動入力',
    'Score this reply locally without sending a paid request.':
      '有料リクエストを送信せず、この返信をローカルで採点します。',
    'Top match': '最も近いモデル',
    'Show fewer matches': '候補を折りたたむ',
    'Show all {{count}} matches': '{{count}} 件の候補をすべて表示',
    'Confidence unavailable': '信頼度を取得できません',
    'fingerprint evidence changed, reload and retry':
      'サンプルが変更されました。再読み込みして再試行してください',
  },
  ru: {
    'Paste reply': 'Вставить ответ',
    'Score reply': 'Оценить',
    Reply: 'Ответ',
    'Manually entered': 'Введено вручную',
    'Score this reply locally without sending a paid request.':
      'Оцените этот ответ локально без платного запроса.',
    'Top match': 'Лучшее совпадение',
    'Show fewer matches': 'Свернуть список',
    'Show all {{count}} matches': 'Показать все совпадения: {{count}}',
    'Confidence unavailable': 'Достоверность недоступна',
    'fingerprint evidence changed, reload and retry':
      'Образцы изменились. Обновите страницу и повторите попытку',
  },
  vi: {
    'Paste reply': 'Dán phản hồi',
    'Score reply': 'Chấm điểm',
    Reply: 'Phản hồi',
    'Manually entered': 'Nhập thủ công',
    'Score this reply locally without sending a paid request.':
      'Chấm điểm phản hồi này cục bộ mà không gửi yêu cầu tính phí.',
    'Top match': 'Khớp nhất',
    'Show fewer matches': 'Thu gọn danh sách',
    'Show all {{count}} matches': 'Hiện tất cả {{count}} kết quả khớp',
    'Confidence unavailable': 'Chưa có độ tin cậy',
    'fingerprint evidence changed, reload and retry':
      'Mẫu đã thay đổi. Hãy tải lại rồi thử lại',
  },
}

for (const locale of followUpTranslationLocales) {
  Object.assign(newKeys[locale], fingerprintReplyTranslations[locale])
}

const keyManagerR35Only = process.env.KEY_MANAGER_R35_ONLY === '1'

// Security audit center: the eight views, the shared request viewer and the
// site-wide IP recording policy. English is the key itself, so the key list is
// single-sourced and every other locale translates the same set.
const securityAuditKeys = [
  'A request processing rule matched this request and was configured to let it through.',
  'API token',
  'Accounts or IP addresses with several failed attempts in the selected period',
  'Actor',
  'After',
  'All audit records',
  'All change types',
  'Allowed range: {{min}}–{{max}} days',
  'Anchor sequence',
  'Anomalies',
  'Audit access required',
  'Audit chain',
  'Audit event',
  'Audit log',
  'Audit logs moved to the security audit center',
  'Audit records',
  'Audit records cleared',
  'Audit records exported',
  'Audit records older than this window are removed by the log cleanup task. 0 keeps every record.',
  'Authentication events',
  'Before',
  'Blocked',
  'Blocked requests were rejected by a request processing rule. Observed cases matched a rule that was configured to let them through.',
  'Blocking, moderation and redaction rules are the request processing plugins. This view reports their status; change them on the Request processing page.',
  'CSV',
  'Categories',
  'Change audit retention',
  'Change type',
  'Changed settings',
  'Clear audit records',
  'Collapse {{name}}',
  'Confirm your identity before changing how long audit records are kept.',
  'Confirm your identity before deleting every audit record.',
  'Confirm your identity before exporting audit records.',
  'Copy message',
  'Copy request ID',
  'Copy setting key',
  'Copy whole request',
  'Credential',
  'Deletes every audit record and keeps one clear marker so the deletion itself stays auditable. This cannot be undone.',
  'Event ID',
  'Every audit record is deleted and a clear marker is kept. This cannot be undone.',
  'Expand {{name}}',
  'Export audit records',
  'Export failed',
  'Failed to clear audit records',
  'Failed to load anomalies',
  'Failed to load audit record',
  'Failed to load audit settings',
  'Failed to load authentication events',
  'Failed to load interception records',
  'Failed to load request processing instances',
  'Failed to load sensitive changes',
  'Failed to load the audit summary',
  'Failed to load the security overview',
  'Failed to update audit retention',
  'Filtered by date range',
  'First broken sequence',
  'First broken sequence {{first}}, missing up to {{missing}}',
  'Full details',
  'Generation',
  'High risk',
  'IP recording',
  'IP recording is a site policy set by an administrator. It cannot be changed here.',
  'Interception category',
  'Interception log',
  'JSON lines',
  'Last 24 hours',
  'Logs do not keep the caller IP. This is a site policy, not a user preference.',
  'Logs keep the caller IP of each request. This is a site policy, not a user preference.',
  'Managed by the administrator',
  'Missing up to sequence',
  'No IP activity in this period',
  'No additional details recorded',
  'No anomalies detected in the last 30 days',
  'No audit records',
  'No audit records in this period',
  'No authentication events in this period',
  'No field matches the search',
  'No high-risk events in this period',
  'No interception records in this period',
  'No message matches the search',
  'No original request content was retained for this record',
  'No repeated authentication failures',
  'No request processing instance for blocking, moderation or redaction is configured',
  'No sensitive changes in this period',
  'No setting values were recorded for this change',
  'Not configured: {{plugins}}',
  'Not verified',
  'Observed',
  'Only a root administrator can change retention.',
  'Only a root administrator can change the IP recording policy.',
  'Only a root administrator can clear audit records.',
  'Open request processing',
  'Open security audit',
  'Original request',
  'Payload size',
  'Raw request',
  'Recent high-risk events',
  'Repeated authentication failures',
  'Request rule and review status',
  'Retained sequence range',
  'Retention',
  'Retention updated',
  'Risk control',
  'Role, credential and retention changes recorded in the audit log',
  'Save retention',
  'Search in request',
  'Secret value changed; the value is not recorded',
  'Security audit',
  'Security audit views',
  'Sensitive changes',
  'Sign-in',
  'Stored size',
  'Suspect hit',
  'The chain is missing rows up to sequence {{missing}}',
  'The chain is not verified for the current records.',
  'The complete record of this event',
  'The first broken sequence is {{first}}',
  'The security audit center shows the same audit records, with authentication, sensitive change, anomaly and retention views.',
  'The stored request body is no longer available',
  'This log database cannot verify the audit chain.',
  'Top IP addresses',
  'Totals start from {{date}}',
  'Unknown model',
  'Unusual sign-in, token and administrator activity in the last 30 days',
  'Verified rows',
  'You need the audit read permission to open the security audit center.',
  '{{blocked}} blocked · {{observed}} observed',
  '{{count}} cases',
  '{{count}} events',
  '{{count}} events in the selected period',
  '{{count}} failed',
  '{{count}} failures',
  '{{count}} matching records',
  '{{count}} messages',
  '{{count}} of {{total}} messages match',
  '{{count}} records',
  '{{count}} records deleted',
  '{{enabled}} of {{total}} instances enabled',
  '{{success}} succeeded · {{failure}} failed',
  '{{count}} matches',
  '{{count}} matches in the raw request',
  '{{count}} usage logs were scanned',
  'Matched category',
  'No match in the raw request',
  'Rule instance or plugin',
  'The scan stopped at its limit, so the counts cover the newest records only.',
  'Automatic ban',
  'Blocked keyword',
  'Flagged after delivery',
  'Observed keyword',
  'Previously flagged message',
  'Rejected by review',
  'Review failed',
  'Reading the original request needs log read permission.',
]

const securityAuditTranslations = {
  en: Object.fromEntries(securityAuditKeys.map((key) => [key, key])),
  zh: {
    'A request processing rule matched this request and was configured to let it through.':
      '请求处理规则匹配到该请求，并被配置为放行。',
    'API token': 'API 令牌',
    'Accounts or IP addresses with several failed attempts in the selected period':
      '所选时段内多次尝试失败的账号或 IP 地址',
    Actor: '操作者',
    After: '变更后',
    'All audit records': '全部审计记录',
    'All change types': '全部变更类型',
    'Allowed range: {{min}}–{{max}} days': '允许范围：{{min}}–{{max}} 天',
    'Anchor sequence': '锚点序列',
    Anomalies: '异常行为',
    'Audit access required': '需要审计访问权限',
    'Audit chain': '审计链',
    'Audit event': '审计事件',
    'Audit log': '审计日志',
    'Audit logs moved to the security audit center':
      '审计日志已移至安全审计中心',
    'Audit records': '审计记录',
    'Audit records cleared': '审计记录已清除',
    'Audit records exported': '审计记录已导出',
    'Audit records older than this window are removed by the log cleanup task. 0 keeps every record.':
      '超过此时段的审计记录会被日志清理任务删除。0 表示保留全部记录。',
    'Authentication events': '认证事件',
    Before: '变更前',
    Blocked: '已拦截',
    'Blocked requests were rejected by a request processing rule. Observed cases matched a rule that was configured to let them through.':
      '已拦截的请求被请求处理规则拒绝。观察中的情况匹配到的是配置为放行的规则。',
    'Blocking, moderation and redaction rules are the request processing plugins. This view reports their status; change them on the Request processing page.':
      '拦截、内容审核和脱敏规则属于请求处理插件。此视图仅展示其状态，请到请求处理页面修改。',
    CSV: 'CSV',
    Categories: '分类',
    'Change audit retention': '修改审计保留期',
    'Change type': '变更类型',
    'Changed settings': '变更的设置',
    'Clear audit records': '清除审计记录',
    'Collapse {{name}}': '折叠{{name}}',
    'Confirm your identity before changing how long audit records are kept.':
      '修改审计记录保留时长前，请先验证身份。',
    'Confirm your identity before deleting every audit record.':
      '删除全部审计记录前，请先验证身份。',
    'Confirm your identity before exporting audit records.':
      '导出审计记录前，请先验证身份。',
    'Copy message': '复制消息',
    'Copy request ID': '复制请求 ID',
    'Copy setting key': '复制设置项',
    'Copy whole request': '复制完整请求',
    Credential: '凭证',
    'Deletes every audit record and keeps one clear marker so the deletion itself stays auditable. This cannot be undone.':
      '删除全部审计记录，并保留一条清除标记，使本次删除本身仍可审计。此操作无法撤销。',
    'Event ID': '事件 ID',
    'Every audit record is deleted and a clear marker is kept. This cannot be undone.':
      '将删除全部审计记录，并保留一条清除标记。此操作无法撤销。',
    'Expand {{name}}': '展开{{name}}',
    'Export audit records': '导出审计记录',
    'Export failed': '导出失败',
    'Failed to clear audit records': '清除审计记录失败',
    'Failed to load anomalies': '加载异常行为失败',
    'Failed to load audit record': '加载审计记录失败',
    'Failed to load audit settings': '加载审计设置失败',
    'Failed to load authentication events': '加载认证事件失败',
    'Failed to load interception records': '加载拦截记录失败',
    'Failed to load request processing instances': '加载请求处理实例失败',
    'Failed to load sensitive changes': '加载敏感变更失败',
    'Failed to load the audit summary': '加载审计摘要失败',
    'Failed to load the security overview': '加载安全概览失败',
    'Failed to update audit retention': '更新审计保留期失败',
    'Filtered by date range': '已按时间范围筛选',
    'First broken sequence': '首个断裂序号',
    'First broken sequence {{first}}, missing up to {{missing}}':
      '首个断裂序号 {{first}}，缺失截至 {{missing}}',
    'Full details': '完整详情',
    Generation: '代次',
    'High risk': '高风险',
    'IP recording': 'IP 记录',
    'IP recording is a site policy set by an administrator. It cannot be changed here.':
      'IP 记录是由管理员设置的站点策略，无法在此修改。',
    'Interception category': '拦截分类',
    'Interception log': '拦截日志',
    'JSON lines': 'JSON 行',
    'Last 24 hours': '最近 24 小时',
    'Logs do not keep the caller IP. This is a site policy, not a user preference.':
      '日志不记录调用方 IP。这是站点策略，不是用户个人偏好。',
    'Logs keep the caller IP of each request. This is a site policy, not a user preference.':
      '日志记录每个请求的调用方 IP。这是站点策略，不是用户个人偏好。',
    'Managed by the administrator': '由管理员管理',
    'Missing up to sequence': '缺失截至序号',
    'No IP activity in this period': '此时段内没有 IP 活动',
    'No additional details recorded': '没有其他已记录的详情',
    'No anomalies detected in the last 30 days': '最近 30 天未检测到异常',
    'No audit records': '没有审计记录',
    'No audit records in this period': '此时段内没有审计记录',
    'No authentication events in this period': '此时段内没有认证事件',
    'No field matches the search': '没有字段匹配搜索',
    'No high-risk events in this period': '此时段内没有高风险事件',
    'No interception records in this period': '此时段内没有拦截记录',
    'No message matches the search': '没有消息匹配搜索',
    'No original request content was retained for this record':
      '此记录未保留原始请求内容',
    'No repeated authentication failures': '没有重复的认证失败',
    'No request processing instance for blocking, moderation or redaction is configured':
      '未配置用于拦截、内容审核或脱敏的请求处理实例',
    'No sensitive changes in this period': '此时段内没有敏感变更',
    'No setting values were recorded for this change': '此变更未记录设置值',
    'Not configured: {{plugins}}': '未配置：{{plugins}}',
    'Not verified': '未验证',
    Observed: '观察中',
    'Only a root administrator can change retention.':
      '只有根管理员可以修改保留期。',
    'Only a root administrator can change the IP recording policy.':
      '只有根管理员可以修改 IP 记录策略。',
    'Only a root administrator can clear audit records.':
      '只有根管理员可以清除审计记录。',
    'Open request processing': '打开请求处理',
    'Open security audit': '打开安全审计',
    'Original request': '原始请求',
    'Payload size': '内容大小',
    'Raw request': '原始请求',
    'Recent high-risk events': '最近高风险事件',
    'Repeated authentication failures': '重复认证失败',
    'Request rule and review status': '请求规则与审核状态',
    'Retained sequence range': '保留序列范围',
    Retention: '保留期',
    'Retention updated': '保留期已更新',
    'Risk control': '风险控制',
    'Role, credential and retention changes recorded in the audit log':
      '审计日志中记录的角色、凭证和保留期变更',
    'Save retention': '保存保留期',
    'Search in request': '在请求中搜索',
    'Secret value changed; the value is not recorded':
      '密钥值已变更；值不被记录',
    'Security audit': '安全审计',
    'Security audit views': '安全审计视图',
    'Sensitive changes': '敏感变更',
    'Sign-in': '登录',
    'Stored size': '存储大小',
    'Suspect hit': '疑似命中',
    'The chain is missing rows up to sequence {{missing}}':
      '审计链缺失截至序号 {{missing}} 的记录',
    'The chain is not verified for the current records.':
      '当前记录未能通过链验证。',
    'The complete record of this event': '此事件的完整记录',
    'The first broken sequence is {{first}}': '首个断裂序号为 {{first}}',
    'The security audit center shows the same audit records, with authentication, sensitive change, anomaly and retention views.':
      '安全审计中心展示同一批审计记录，并提供认证、敏感变更、异常行为和保留期视图。',
    'The stored request body is no longer available':
      '已存储的请求内容不再可用',
    'This log database cannot verify the audit chain.':
      '当前日志数据库无法验证审计链。',
    'Top IP addresses': '主要 IP 地址',
    'Totals start from {{date}}': '总计自 {{date}} 起',
    'Unknown model': '未知模型',
    'Unusual sign-in, token and administrator activity in the last 30 days':
      '最近 30 天异常的登录、令牌和管理员活动',
    'Verified rows': '已验证行数',
    'You need the audit read permission to open the security audit center.':
      '你需要审计读取权限才能打开安全审计中心。',
    '{{blocked}} blocked · {{observed}} observed':
      '{{blocked}} 已拦截 · {{observed}} 观察中',
    '{{count}} cases': '{{count}} 个案例',
    '{{count}} events': '{{count}} 个事件',
    '{{count}} events in the selected period': '所选时段内 {{count}} 个事件',
    '{{count}} failed': '{{count}} 次失败',
    '{{count}} failures': '{{count}} 次失败',
    '{{count}} matching records': '{{count}} 条匹配记录',
    '{{count}} messages': '{{count}} 条消息',
    '{{count}} of {{total}} messages match': '{{count}}/{{total}} 条消息匹配',
    '{{count}} records': '{{count}} 条记录',
    '{{count}} records deleted': '已删除 {{count}} 条记录',
    '{{enabled}} of {{total}} instances enabled':
      '{{total}} 个实例中 {{enabled}} 个已启用',
    '{{success}} succeeded · {{failure}} failed':
      '{{success}} 次成功 · {{failure}} 次失败',
    '{{count}} matches': '{{count}} 处匹配',
    '{{count}} matches in the raw request': '原始请求中有 {{count}} 处匹配',
    '{{count}} usage logs were scanned': '已扫描 {{count}} 条使用日志',
    'Matched category': '匹配类别',
    'No match in the raw request': '原始请求中没有匹配内容',
    'Rule instance or plugin': '规则实例或插件',
    'The scan stopped at its limit, so the counts cover the newest records only.':
      '扫描在达到上限时停止，因此计数只覆盖最新的记录。',
    'Automatic ban': '自动封禁',
    'Blocked keyword': '拦截关键词',
    'Flagged after delivery': '投递后标记',
    'Observed keyword': '观察关键词',
    'Previously flagged message': '曾标记的消息',
    'Rejected by review': '审核拒绝',
    'Review failed': '审核失败',
    'Reading the original request needs log read permission.':
      '读取原始请求需要日志读取权限。',
  },
  'zh-TW': {
    'A request processing rule matched this request and was configured to let it through.':
      '請求處理規則匹配到該請求，並被設定為放行。',
    'API token': 'API 權杖',
    'Accounts or IP addresses with several failed attempts in the selected period':
      '所選時段內多次嘗試失敗的帳號或 IP 位址',
    Actor: '操作者',
    After: '變更後',
    'All audit records': '全部審計記錄',
    'All change types': '全部變更類型',
    'Allowed range: {{min}}–{{max}} days': '允許範圍：{{min}}–{{max}} 天',
    'Anchor sequence': '錨點序號',
    Anomalies: '異常行為',
    'Audit access required': '需要審計存取權限',
    'Audit chain': '審計鏈',
    'Audit event': '審計事件',
    'Audit log': '審計日誌',
    'Audit logs moved to the security audit center':
      '審計日誌已移至安全審計中心',
    'Audit records': '審計記錄',
    'Audit records cleared': '審計記錄已清除',
    'Audit records exported': '審計記錄已匯出',
    'Audit records older than this window are removed by the log cleanup task. 0 keeps every record.':
      '超過此時段的審計記錄會被日誌清理任務刪除。0 表示保留全部記錄。',
    'Authentication events': '認證事件',
    Before: '變更前',
    Blocked: '已攔截',
    'Blocked requests were rejected by a request processing rule. Observed cases matched a rule that was configured to let them through.':
      '已攔截的請求被請求處理規則拒絕。觀察中的情況匹配到的是設定為放行的規則。',
    'Blocking, moderation and redaction rules are the request processing plugins. This view reports their status; change them on the Request processing page.':
      '攔截、內容審核和脫敏規則屬於請求處理外掛。此檢視僅顯示其狀態，請到請求處理頁面修改。',
    CSV: 'CSV',
    Categories: '分類',
    'Change audit retention': '修改審計保留期',
    'Change type': '變更類型',
    'Changed settings': '變更的設定',
    'Clear audit records': '清除審計記錄',
    'Collapse {{name}}': '收合{{name}}',
    'Confirm your identity before changing how long audit records are kept.':
      '修改審計記錄保留時長前，請先驗證身分。',
    'Confirm your identity before deleting every audit record.':
      '刪除全部審計記錄前，請先驗證身分。',
    'Confirm your identity before exporting audit records.':
      '匯出審計記錄前，請先驗證身分。',
    'Copy message': '複製訊息',
    'Copy request ID': '複製請求 ID',
    'Copy setting key': '複製設定項目',
    'Copy whole request': '複製完整請求',
    Credential: '憑證',
    'Deletes every audit record and keeps one clear marker so the deletion itself stays auditable. This cannot be undone.':
      '刪除全部審計記錄，並保留一筆清除標記，使本次刪除本身仍可審計。此操作無法復原。',
    'Event ID': '事件 ID',
    'Every audit record is deleted and a clear marker is kept. This cannot be undone.':
      '將刪除全部審計記錄，並保留一筆清除標記。此操作無法復原。',
    'Expand {{name}}': '展開{{name}}',
    'Export audit records': '匯出審計記錄',
    'Export failed': '匯出失敗',
    'Failed to clear audit records': '清除審計記錄失敗',
    'Failed to load anomalies': '載入異常行為失敗',
    'Failed to load audit record': '載入審計記錄失敗',
    'Failed to load audit settings': '載入審計設定失敗',
    'Failed to load authentication events': '載入認證事件失敗',
    'Failed to load interception records': '載入攔截記錄失敗',
    'Failed to load request processing instances': '載入請求處理實例失敗',
    'Failed to load sensitive changes': '載入敏感變更失敗',
    'Failed to load the audit summary': '載入審計摘要失敗',
    'Failed to load the security overview': '載入安全概覽失敗',
    'Failed to update audit retention': '更新審計保留期失敗',
    'Filtered by date range': '已依時間範圍篩選',
    'First broken sequence': '首個斷裂序號',
    'First broken sequence {{first}}, missing up to {{missing}}':
      '首個斷裂序號 {{first}}，缺失截至 {{missing}}',
    'Full details': '完整詳情',
    Generation: '世代',
    'High risk': '高風險',
    'IP recording': 'IP 記錄',
    'IP recording is a site policy set by an administrator. It cannot be changed here.':
      'IP 記錄是由管理員設定的站點策略，無法在此修改。',
    'Interception category': '攔截分類',
    'Interception log': '攔截日誌',
    'JSON lines': 'JSON 行',
    'Last 24 hours': '最近 24 小時',
    'Logs do not keep the caller IP. This is a site policy, not a user preference.':
      '日誌不記錄呼叫方 IP。這是站點策略，不是使用者個人偏好。',
    'Logs keep the caller IP of each request. This is a site policy, not a user preference.':
      '日誌記錄每個請求的呼叫方 IP。這是站點策略，不是使用者個人偏好。',
    'Managed by the administrator': '由管理員管理',
    'Missing up to sequence': '缺失截至序號',
    'No IP activity in this period': '此時段內沒有 IP 活動',
    'No additional details recorded': '沒有其他已記錄的詳情',
    'No anomalies detected in the last 30 days': '最近 30 天未偵測到異常',
    'No audit records': '沒有審計記錄',
    'No audit records in this period': '此時段內沒有審計記錄',
    'No authentication events in this period': '此時段內沒有認證事件',
    'No field matches the search': '沒有欄位符合搜尋',
    'No high-risk events in this period': '此時段內沒有高風險事件',
    'No interception records in this period': '此時段內沒有攔截記錄',
    'No message matches the search': '沒有訊息符合搜尋',
    'No original request content was retained for this record':
      '此記錄未保留原始請求內容',
    'No repeated authentication failures': '沒有重複的認證失敗',
    'No request processing instance for blocking, moderation or redaction is configured':
      '未設定用於攔截、內容審核或脫敏的請求處理實例',
    'No sensitive changes in this period': '此時段內沒有敏感變更',
    'No setting values were recorded for this change': '此變更未記錄設定值',
    'Not configured: {{plugins}}': '未設定：{{plugins}}',
    'Not verified': '未驗證',
    Observed: '觀察中',
    'Only a root administrator can change retention.':
      '只有根管理員可以修改保留期。',
    'Only a root administrator can change the IP recording policy.':
      '只有根管理員可以修改 IP 記錄策略。',
    'Only a root administrator can clear audit records.':
      '只有根管理員可以清除審計記錄。',
    'Open request processing': '開啟請求處理',
    'Open security audit': '開啟安全審計',
    'Original request': '原始請求',
    'Payload size': '內容大小',
    'Raw request': '原始請求',
    'Recent high-risk events': '最近高風險事件',
    'Repeated authentication failures': '重複認證失敗',
    'Request rule and review status': '請求規則與審核狀態',
    'Retained sequence range': '保留序列範圍',
    Retention: '保留期',
    'Retention updated': '保留期已更新',
    'Risk control': '風險控制',
    'Role, credential and retention changes recorded in the audit log':
      '審計日誌中記錄的角色、憑證和保留期變更',
    'Save retention': '儲存保留期',
    'Search in request': '在請求中搜尋',
    'Secret value changed; the value is not recorded':
      '密鑰值已變更；值不被記錄',
    'Security audit': '安全審計',
    'Security audit views': '安全審計檢視',
    'Sensitive changes': '敏感變更',
    'Sign-in': '登入',
    'Stored size': '儲存大小',
    'Suspect hit': '疑似命中',
    'The chain is missing rows up to sequence {{missing}}':
      '審計鏈缺失截至序號 {{missing}} 的記錄',
    'The chain is not verified for the current records.':
      '目前記錄未能通過鏈驗證。',
    'The complete record of this event': '此事件的完整記錄',
    'The first broken sequence is {{first}}': '首個斷裂序號為 {{first}}',
    'The security audit center shows the same audit records, with authentication, sensitive change, anomaly and retention views.':
      '安全審計中心顯示同一批審計記錄，並提供認證、敏感變更、異常行為和保留期檢視。',
    'The stored request body is no longer available':
      '已儲存的請求內容不再可用',
    'This log database cannot verify the audit chain.':
      '目前日誌資料庫無法驗證審計鏈。',
    'Top IP addresses': '主要 IP 位址',
    'Totals start from {{date}}': '總計自 {{date}} 起',
    'Unknown model': '未知模型',
    'Unusual sign-in, token and administrator activity in the last 30 days':
      '最近 30 天異常的登入、權杖和管理員活動',
    'Verified rows': '已驗證列數',
    'You need the audit read permission to open the security audit center.':
      '你需要審計讀取權限才能開啟安全審計中心。',
    '{{blocked}} blocked · {{observed}} observed':
      '{{blocked}} 已攔截 · {{observed}} 觀察中',
    '{{count}} cases': '{{count}} 個案例',
    '{{count}} events': '{{count}} 個事件',
    '{{count}} events in the selected period': '所選時段內 {{count}} 個事件',
    '{{count}} failed': '{{count}} 次失敗',
    '{{count}} failures': '{{count}} 次失敗',
    '{{count}} matching records': '{{count}} 筆符合記錄',
    '{{count}} messages': '{{count}} 則訊息',
    '{{count}} of {{total}} messages match': '{{count}}/{{total}} 則訊息符合',
    '{{count}} records': '{{count}} 筆記錄',
    '{{count}} records deleted': '已刪除 {{count}} 筆記錄',
    '{{enabled}} of {{total}} instances enabled':
      '{{total}} 個實例中 {{enabled}} 個已啟用',
    '{{success}} succeeded · {{failure}} failed':
      '{{success}} 次成功 · {{failure}} 次失敗',
    '{{count}} matches': '{{count}} 處符合',
    '{{count}} matches in the raw request': '原始請求中有 {{count}} 處符合',
    '{{count}} usage logs were scanned': '已掃描 {{count}} 筆使用記錄',
    'Matched category': '符合類別',
    'No match in the raw request': '原始請求中沒有符合內容',
    'Rule instance or plugin': '規則實例或外掛',
    'The scan stopped at its limit, so the counts cover the newest records only.':
      '掃描達到上限時停止，因此計數只涵蓋最新的記錄。',
    'Automatic ban': '自動封禁',
    'Blocked keyword': '攔截關鍵字',
    'Flagged after delivery': '投遞後標記',
    'Observed keyword': '觀察關鍵字',
    'Previously flagged message': '曾標記的訊息',
    'Rejected by review': '審核拒絕',
    'Review failed': '審核失敗',
    'Reading the original request needs log read permission.':
      '讀取原始請求需要日誌讀取權限。',
  },
  fr: {
    'A request processing rule matched this request and was configured to let it through.':
      'Une règle de traitement des requêtes a correspondé à cette requête et est configurée pour la laisser passer.',
    'API token': 'Jeton API',
    'Accounts or IP addresses with several failed attempts in the selected period':
      'Comptes ou adresses IP ayant échoué plusieurs fois sur la période sélectionnée',
    Actor: 'Acteur',
    After: 'Après',
    'All audit records': 'Tous les enregistrements d’audit',
    'All change types': 'Tous les types de modification',
    'Allowed range: {{min}}–{{max}} days':
      'Plage autorisée : {{min}}–{{max}} jours',
    'Anchor sequence': 'Séquence d’ancrage',
    Anomalies: 'Anomalies',
    'Audit access required': 'Accès à l’audit requis',
    'Audit chain': 'Chaîne d’audit',
    'Audit event': 'Événement d’audit',
    'Audit log': 'Journal d’audit',
    'Audit logs moved to the security audit center':
      'Les journaux d’audit sont désormais dans le centre d’audit de sécurité',
    'Audit records': 'Enregistrements d’audit',
    'Audit records cleared': 'Enregistrements d’audit effacés',
    'Audit records exported': 'Enregistrements d’audit exportés',
    'Audit records older than this window are removed by the log cleanup task. 0 keeps every record.':
      'Les enregistrements d’audit plus anciens que cette fenêtre sont supprimés par la tâche de nettoyage des journaux. 0 conserve tout.',
    'Authentication events': 'Événements d’authentification',
    Before: 'Avant',
    Blocked: 'Bloquées',
    'Blocked requests were rejected by a request processing rule. Observed cases matched a rule that was configured to let them through.':
      'Les requêtes bloquées ont été rejetées par une règle de traitement. Les cas observés correspondaient à une règle configurée pour les laisser passer.',
    'Blocking, moderation and redaction rules are the request processing plugins. This view reports their status; change them on the Request processing page.':
      'Les règles de blocage, de modération et de masquage sont les plugins de traitement des requêtes. Cette vue indique leur état ; modifiez-les sur la page Traitement des requêtes.',
    CSV: 'CSV',
    Categories: 'Catégories',
    'Change audit retention': 'Modifier la rétention d’audit',
    'Change type': 'Type de modification',
    'Changed settings': 'Paramètres modifiés',
    'Clear audit records': 'Effacer les enregistrements d’audit',
    'Collapse {{name}}': 'Réduire {{name}}',
    'Confirm your identity before changing how long audit records are kept.':
      'Confirmez votre identité avant de modifier la durée de conservation des enregistrements d’audit.',
    'Confirm your identity before deleting every audit record.':
      'Confirmez votre identité avant de supprimer tous les enregistrements d’audit.',
    'Confirm your identity before exporting audit records.':
      'Confirmez votre identité avant d’exporter les enregistrements d’audit.',
    'Copy message': 'Copier le message',
    'Copy request ID': 'Copier l’ID de requête',
    'Copy setting key': 'Copier la clé du paramètre',
    'Copy whole request': 'Copier toute la requête',
    Credential: 'Identifiant',
    'Deletes every audit record and keeps one clear marker so the deletion itself stays auditable. This cannot be undone.':
      'Supprime tous les enregistrements d’audit et conserve un marqueur d’effacement pour que la suppression reste auditable. Action irréversible.',
    'Event ID': 'ID d’événement',
    'Every audit record is deleted and a clear marker is kept. This cannot be undone.':
      'Tous les enregistrements d’audit sont supprimés et un marqueur d’effacement est conservé. Action irréversible.',
    'Expand {{name}}': 'Développer {{name}}',
    'Export audit records': 'Exporter les enregistrements d’audit',
    'Export failed': 'Échec de l’export',
    'Failed to clear audit records':
      'Échec de l’effacement des enregistrements d’audit',
    'Failed to load anomalies': 'Échec du chargement des anomalies',
    'Failed to load audit record':
      'Échec du chargement de l’enregistrement d’audit',
    'Failed to load audit settings':
      'Échec du chargement des paramètres d’audit',
    'Failed to load authentication events':
      'Échec du chargement des événements d’authentification',
    'Failed to load interception records': 'Échec du chargement des blocages',
    'Failed to load request processing instances':
      'Échec du chargement des instances de traitement',
    'Failed to load sensitive changes':
      'Échec du chargement des modifications sensibles',
    'Failed to load the audit summary': 'Échec du chargement du résumé d’audit',
    'Failed to load the security overview':
      'Échec du chargement de la vue de sécurité',
    'Failed to update audit retention':
      'Échec de la mise à jour de la rétention d’audit',
    'Filtered by date range': 'Filtré par période',
    'First broken sequence': 'Première séquence rompue',
    'First broken sequence {{first}}, missing up to {{missing}}':
      'Première séquence rompue {{first}}, manquante jusqu’à {{missing}}',
    'Full details': 'Détails complets',
    Generation: 'Génération',
    'High risk': 'Risque élevé',
    'IP recording': 'Enregistrement IP',
    'IP recording is a site policy set by an administrator. It cannot be changed here.':
      'L’enregistrement IP est une politique du site définie par un administrateur. Elle ne peut pas être modifiée ici.',
    'Interception category': 'Catégorie d’interception',
    'Interception log': 'Journal d’interception',
    'JSON lines': 'Lignes JSON',
    'Last 24 hours': 'Dernières 24 heures',
    'Logs do not keep the caller IP. This is a site policy, not a user preference.':
      'Les journaux ne conservent pas l’IP de l’appelant. C’est une politique du site, pas une préférence utilisateur.',
    'Logs keep the caller IP of each request. This is a site policy, not a user preference.':
      'Les journaux conservent l’IP de l’appelant de chaque requête. C’est une politique du site, pas une préférence utilisateur.',
    'Managed by the administrator': 'Géré par l’administrateur',
    'Missing up to sequence': 'Manquant jusqu’à la séquence',
    'No IP activity in this period': 'Aucune activité IP sur cette période',
    'No additional details recorded': 'Aucun détail supplémentaire enregistré',
    'No anomalies detected in the last 30 days':
      'Aucune anomalie détectée sur 30 jours',
    'No audit records': 'Aucun enregistrement d’audit',
    'No audit records in this period':
      'Aucun enregistrement d’audit sur cette période',
    'No authentication events in this period':
      'Aucun événement d’authentification sur cette période',
    'No field matches the search': 'Aucun champ ne correspond à la recherche',
    'No high-risk events in this period':
      'Aucun événement à risque élevé sur cette période',
    'No interception records in this period':
      'Aucune interception sur cette période',
    'No message matches the search':
      'Aucun message ne correspond à la recherche',
    'No original request content was retained for this record':
      'Aucun contenu de requête d’origine n’a été conservé pour cet enregistrement',
    'No repeated authentication failures':
      'Aucun échec d’authentification répété',
    'No request processing instance for blocking, moderation or redaction is configured':
      'Aucune instance de traitement des requêtes pour le blocage, la modération ou le masquage n’est configurée',
    'No sensitive changes in this period':
      'Aucune modification sensible sur cette période',
    'No setting values were recorded for this change':
      'Aucune valeur de paramètre n’a été enregistrée pour cette modification',
    'Not configured: {{plugins}}': 'Non configuré : {{plugins}}',
    'Not verified': 'Non vérifié',
    Observed: 'Observé',
    'Only a root administrator can change retention.':
      'Seul un administrateur racine peut modifier la rétention.',
    'Only a root administrator can change the IP recording policy.':
      'Seul un administrateur racine peut modifier la politique d’enregistrement IP.',
    'Only a root administrator can clear audit records.':
      'Seul un administrateur racine peut effacer les enregistrements d’audit.',
    'Open request processing': 'Ouvrir le traitement des requêtes',
    'Open security audit': 'Ouvrir l’audit de sécurité',
    'Original request': 'Requête d’origine',
    'Payload size': 'Taille du contenu',
    'Raw request': 'Requête brute',
    'Recent high-risk events': 'Événements à risque élevé récents',
    'Repeated authentication failures': 'Échecs d’authentification répétés',
    'Request rule and review status': 'Règle de requête et état de revue',
    'Retained sequence range': 'Plage de séquences conservée',
    Retention: 'Rétention',
    'Retention updated': 'Rétention mise à jour',
    'Risk control': 'Contrôle des risques',
    'Role, credential and retention changes recorded in the audit log':
      'Modifications de rôle, d’identifiant et de rétention consignées dans le journal d’audit',
    'Save retention': 'Enregistrer la rétention',
    'Search in request': 'Rechercher dans la requête',
    'Secret value changed; the value is not recorded':
      'Valeur secrète modifiée ; la valeur n’est pas enregistrée',
    'Security audit': 'Audit de sécurité',
    'Security audit views': 'Vues de l’audit de sécurité',
    'Sensitive changes': 'Modifications sensibles',
    'Sign-in': 'Connexion',
    'Stored size': 'Taille stockée',
    'Suspect hit': 'Correspondance suspecte',
    'The chain is missing rows up to sequence {{missing}}':
      'La chaîne manque des lignes jusqu’à la séquence {{missing}}',
    'The chain is not verified for the current records.':
      'La chaîne n’est pas vérifiée pour les enregistrements actuels.',
    'The complete record of this event':
      'L’enregistrement complet de cet événement',
    'The first broken sequence is {{first}}':
      'La première séquence rompue est {{first}}',
    'The security audit center shows the same audit records, with authentication, sensitive change, anomaly and retention views.':
      'Le centre d’audit de sécurité affiche les mêmes enregistrements, avec des vues d’authentification, de modifications sensibles, d’anomalies et de rétention.',
    'The stored request body is no longer available':
      'Le corps de requête stocké n’est plus disponible',
    'This log database cannot verify the audit chain.':
      'Cette base de journalisation ne peut pas vérifier la chaîne d’audit.',
    'Top IP addresses': 'Principales adresses IP',
    'Totals start from {{date}}': 'Les totaux commencent au {{date}}',
    'Unknown model': 'Modèle inconnu',
    'Unusual sign-in, token and administrator activity in the last 30 days':
      'Activité inhabituelle de connexion, de jeton et d’administration sur 30 jours',
    'Verified rows': 'Lignes vérifiées',
    'You need the audit read permission to open the security audit center.':
      'Vous avez besoin de l’autorisation de lecture d’audit pour ouvrir le centre d’audit de sécurité.',
    '{{blocked}} blocked · {{observed}} observed':
      '{{blocked}} bloqués · {{observed}} observés',
    '{{count}} cases': '{{count}} cas',
    '{{count}} events': '{{count}} événements',
    '{{count}} events in the selected period':
      '{{count}} événements sur la période sélectionnée',
    '{{count}} failed': '{{count}} échecs',
    '{{count}} failures': '{{count}} échecs',
    '{{count}} matching records': '{{count}} enregistrements correspondants',
    '{{count}} messages': '{{count}} messages',
    '{{count}} of {{total}} messages match':
      '{{count}} sur {{total}} messages correspondent',
    '{{count}} records': '{{count}} enregistrements',
    '{{count}} records deleted': '{{count}} enregistrements supprimés',
    '{{enabled}} of {{total}} instances enabled':
      '{{enabled}} sur {{total}} instances activées',
    '{{success}} succeeded · {{failure}} failed':
      '{{success}} réussis · {{failure}} échoués',
    '{{count}} matches': '{{count}} correspondances',
    '{{count}} matches in the raw request':
      '{{count}} correspondances dans la requête brute',
    '{{count}} usage logs were scanned':
      '{{count}} journaux d’utilisation analysés',
    'Matched category': 'Catégorie correspondante',
    'No match in the raw request':
      'Aucune correspondance dans la requête brute',
    'Rule instance or plugin': 'Instance de règle ou plugin',
    'The scan stopped at its limit, so the counts cover the newest records only.':
      'L’analyse s’est arrêtée à sa limite ; les comptes ne couvrent donc que les enregistrements les plus récents.',
    'Automatic ban': 'Bannissement automatique',
    'Blocked keyword': 'Mot-clé bloqué',
    'Flagged after delivery': 'Signalé après livraison',
    'Observed keyword': 'Mot-clé observé',
    'Previously flagged message': 'Message déjà signalé',
    'Rejected by review': 'Rejeté par la revue',
    'Review failed': 'Échec de la revue',
    'Reading the original request needs log read permission.':
      'La lecture de la requête d’origine nécessite l’autorisation de lecture des journaux.',
  },
  ja: {
    'A request processing rule matched this request and was configured to let it through.':
      'リクエスト処理ルールがこのリクエストに一致し、通過させる設定になっています。',
    'API token': 'API トークン',
    'Accounts or IP addresses with several failed attempts in the selected period':
      '選択期間中に複数回失敗したアカウントまたは IP アドレス',
    Actor: '実行者',
    After: '変更後',
    'All audit records': 'すべての監査記録',
    'All change types': 'すべての変更種別',
    'Allowed range: {{min}}–{{max}} days': '許可範囲：{{min}}–{{max}} 日',
    'Anchor sequence': 'アンカーシーケンス',
    Anomalies: '異常動作',
    'Audit access required': '監査の閲覧権限が必要です',
    'Audit chain': '監査チェーン',
    'Audit event': '監査イベント',
    'Audit log': '監査ログ',
    'Audit logs moved to the security audit center':
      '監査ログはセキュリティ監査センターに移しました',
    'Audit records': '監査記録',
    'Audit records cleared': '監査記録を削除しました',
    'Audit records exported': '監査記録をエクスポートしました',
    'Audit records older than this window are removed by the log cleanup task. 0 keeps every record.':
      'この期間より古い監査記録はログ整理タスクで削除されます。0 はすべての記録を保持します。',
    'Authentication events': '認証イベント',
    Before: '変更前',
    Blocked: 'ブロック済み',
    'Blocked requests were rejected by a request processing rule. Observed cases matched a rule that was configured to let them through.':
      'ブロックされたリクエストはリクエスト処理ルールにより拒否されました。観測中は通過させる設定のルールに一致したケースです。',
    'Blocking, moderation and redaction rules are the request processing plugins. This view reports their status; change them on the Request processing page.':
      'ブロック・モデレーション・マスキングのルールはリクエスト処理プラグインです。このビューは状態のみを表示し、変更はリクエスト処理ページで行います。',
    CSV: 'CSV',
    Categories: '分類',
    'Change audit retention': '監査の保持期間を変更',
    'Change type': '変更種別',
    'Changed settings': '変更された設定',
    'Clear audit records': '監査記録を削除',
    'Collapse {{name}}': '{{name}} を折りたたむ',
    'Confirm your identity before changing how long audit records are kept.':
      '監査記録の保持期間を変更する前に本人確認を行ってください。',
    'Confirm your identity before deleting every audit record.':
      'すべての監査記録を削除する前に本人確認を行ってください。',
    'Confirm your identity before exporting audit records.':
      '監査記録をエクスポートする前に本人確認を行ってください。',
    'Copy message': 'メッセージをコピー',
    'Copy request ID': 'リクエスト ID をコピー',
    'Copy setting key': '設定キーをコピー',
    'Copy whole request': 'リクエスト全体をコピー',
    Credential: '認証情報',
    'Deletes every audit record and keeps one clear marker so the deletion itself stays auditable. This cannot be undone.':
      'すべての監査記録を削除し、削除自体を監査できるよう削除マーカーを 1 件残します。元に戻せません。',
    'Event ID': 'イベント ID',
    'Every audit record is deleted and a clear marker is kept. This cannot be undone.':
      'すべての監査記録を削除し、削除マーカーを 1 件残します。元に戻せません。',
    'Expand {{name}}': '{{name}} を展開',
    'Export audit records': '監査記録をエクスポート',
    'Export failed': 'エクスポートに失敗しました',
    'Failed to clear audit records': '監査記録の削除に失敗しました',
    'Failed to load anomalies': '異常動作の読み込みに失敗しました',
    'Failed to load audit record': '監査記録の読み込みに失敗しました',
    'Failed to load audit settings': '監査設定の読み込みに失敗しました',
    'Failed to load authentication events':
      '認証イベントの読み込みに失敗しました',
    'Failed to load interception records':
      'ブロック記録の読み込みに失敗しました',
    'Failed to load request processing instances':
      'リクエスト処理インスタンスの読み込みに失敗しました',
    'Failed to load sensitive changes': '重要な変更の読み込みに失敗しました',
    'Failed to load the audit summary': '監査サマリーの読み込みに失敗しました',
    'Failed to load the security overview':
      'セキュリティ概要の読み込みに失敗しました',
    'Failed to update audit retention': '監査の保持期間の更新に失敗しました',
    'Filtered by date range': '期間で絞り込み済み',
    'First broken sequence': '最初の途切れたシーケンス',
    'First broken sequence {{first}}, missing up to {{missing}}':
      '最初の途切れたシーケンス {{first}}、{{missing}} まで欠落',
    'Full details': '詳細全体',
    Generation: '世代',
    'High risk': '高リスク',
    'IP recording': 'IP 記録',
    'IP recording is a site policy set by an administrator. It cannot be changed here.':
      'IP 記録は管理者が設定するサイトポリシーです。ここでは変更できません。',
    'Interception category': 'ブロック分類',
    'Interception log': 'ブロックログ',
    'JSON lines': 'JSON 行',
    'Last 24 hours': '直近 24 時間',
    'Logs do not keep the caller IP. This is a site policy, not a user preference.':
      'ログは呼び出し元 IP を保存しません。これはサイトポリシーであり、ユーザー設定ではありません。',
    'Logs keep the caller IP of each request. This is a site policy, not a user preference.':
      'ログは各リクエストの呼び出し元 IP を保存します。これはサイトポリシーであり、ユーザー設定ではありません。',
    'Managed by the administrator': '管理者が管理',
    'Missing up to sequence': '欠落範囲の上限シーケンス',
    'No IP activity in this period': 'この期間に IP の活動はありません',
    'No additional details recorded': '追加の詳細は記録されていません',
    'No anomalies detected in the last 30 days':
      '直近 30 日で異常は検出されていません',
    'No audit records': '監査記録はありません',
    'No audit records in this period': 'この期間に監査記録はありません',
    'No authentication events in this period':
      'この期間に認証イベントはありません',
    'No field matches the search': '検索に一致する項目はありません',
    'No high-risk events in this period':
      'この期間に高リスクイベントはありません',
    'No interception records in this period':
      'この期間にブロック記録はありません',
    'No message matches the search': '検索に一致するメッセージはありません',
    'No original request content was retained for this record':
      'この記録には元のリクエスト内容が保持されていません',
    'No repeated authentication failures': '繰り返しの認証失敗はありません',
    'No request processing instance for blocking, moderation or redaction is configured':
      'ブロック・モデレーション・マスキング用のリクエスト処理インスタンスが設定されていません',
    'No sensitive changes in this period': 'この期間に重要な変更はありません',
    'No setting values were recorded for this change':
      'この変更には設定値が記録されていません',
    'Not configured: {{plugins}}': '未設定：{{plugins}}',
    'Not verified': '未検証',
    Observed: '観測中',
    'Only a root administrator can change retention.':
      '保持期間を変更できるのはルート管理者のみです。',
    'Only a root administrator can change the IP recording policy.':
      'IP 記録ポリシーを変更できるのはルート管理者のみです。',
    'Only a root administrator can clear audit records.':
      '監査記録を削除できるのはルート管理者のみです。',
    'Open request processing': 'リクエスト処理を開く',
    'Open security audit': 'セキュリティ監査を開く',
    'Original request': '元のリクエスト',
    'Payload size': '内容サイズ',
    'Raw request': '生のリクエスト',
    'Recent high-risk events': '最近の高リスクイベント',
    'Repeated authentication failures': '繰り返しの認証失敗',
    'Request rule and review status': 'リクエストルールと審査状況',
    'Retained sequence range': '保持シーケンス範囲',
    Retention: '保持期間',
    'Retention updated': '保持期間を更新しました',
    'Risk control': 'リスク管理',
    'Role, credential and retention changes recorded in the audit log':
      '監査ログに記録されたロール・認証情報・保持期間の変更',
    'Save retention': '保持期間を保存',
    'Search in request': 'リクエスト内を検索',
    'Secret value changed; the value is not recorded':
      'シークレット値が変更されました。値は記録されません',
    'Security audit': 'セキュリティ監査',
    'Security audit views': 'セキュリティ監査ビュー',
    'Sensitive changes': '重要な変更',
    'Sign-in': 'サインイン',
    'Stored size': '保存サイズ',
    'Suspect hit': '要注意の一致',
    'The chain is missing rows up to sequence {{missing}}':
      'チェーンは {{missing}} まで行が欠落しています',
    'The chain is not verified for the current records.':
      '現在の記録ではチェーンは検証されていません。',
    'The complete record of this event': 'このイベントの完全な記録',
    'The first broken sequence is {{first}}':
      '最初の途切れたシーケンスは {{first}} です',
    'The security audit center shows the same audit records, with authentication, sensitive change, anomaly and retention views.':
      'セキュリティ監査センターは同じ監査記録を表示し、認証・重要な変更・異常動作・保持期間のビューを提供します。',
    'The stored request body is no longer available':
      '保存されたリクエスト本文は利用できません',
    'This log database cannot verify the audit chain.':
      'このログデータベースは監査チェーンを検証できません。',
    'Top IP addresses': '上位 IP アドレス',
    'Totals start from {{date}}': '合計は {{date}} 以降',
    'Unknown model': '不明なモデル',
    'Unusual sign-in, token and administrator activity in the last 30 days':
      '直近 30 日の不審なサインイン・トークン・管理者操作',
    'Verified rows': '検証済み行数',
    'You need the audit read permission to open the security audit center.':
      'セキュリティ監査センターを開くには監査の閲覧権限が必要です。',
    '{{blocked}} blocked · {{observed}} observed':
      '{{blocked}} ブロック · {{observed}} 観測中',
    '{{count}} cases': '{{count}} 件',
    '{{count}} events': '{{count}} 件のイベント',
    '{{count}} events in the selected period':
      '選択期間中に {{count}} 件のイベント',
    '{{count}} failed': '{{count}} 件失敗',
    '{{count}} failures': '{{count}} 件の失敗',
    '{{count}} matching records': '{{count}} 件の一致する記録',
    '{{count}} messages': '{{count}} 件のメッセージ',
    '{{count}} of {{total}} messages match':
      '{{total}} 件中 {{count}} 件のメッセージが一致',
    '{{count}} records': '{{count}} 件の記録',
    '{{count}} records deleted': '{{count}} 件の記録を削除しました',
    '{{enabled}} of {{total}} instances enabled':
      '{{total}} 件中 {{enabled}} 件のインスタンスが有効',
    '{{success}} succeeded · {{failure}} failed':
      '{{success}} 件成功 · {{failure}} 件失敗',
    '{{count}} matches': '{{count}} 件一致',
    '{{count}} matches in the raw request':
      '生のリクエスト内で {{count}} 件一致',
    '{{count}} usage logs were scanned': '{{count}} 件の使用ログを走査しました',
    'Matched category': '一致したカテゴリ',
    'No match in the raw request': '生のリクエストに一致する内容はありません',
    'Rule instance or plugin': 'ルールインスタンスまたはプラグイン',
    'The scan stopped at its limit, so the counts cover the newest records only.':
      '走査は上限に達したため停止し、集計は最新の記録のみを対象としています。',
    'Automatic ban': '自動利用停止',
    'Blocked keyword': 'ブロックしたキーワード',
    'Flagged after delivery': '配信後に検出',
    'Observed keyword': '観察したキーワード',
    'Previously flagged message': '以前に検出されたメッセージ',
    'Rejected by review': 'レビューで拒否',
    'Review failed': 'レビュー失敗',
    'Reading the original request needs log read permission.':
      '生のリクエストの閲覧にはログ閲覧権限が必要です。',
  },
  ru: {
    'A request processing rule matched this request and was configured to let it through.':
      'Правило обработки запросов совпало с этим запросом и настроено на пропуск.',
    'API token': 'API-токен',
    'Accounts or IP addresses with several failed attempts in the selected period':
      'Учётные записи или IP-адреса с несколькими неудачными попытками за выбранный период',
    Actor: 'Исполнитель',
    After: 'После',
    'All audit records': 'Все записи аудита',
    'All change types': 'Все типы изменений',
    'Allowed range: {{min}}–{{max}} days':
      'Допустимый диапазон: {{min}}–{{max}} дн.',
    'Anchor sequence': 'Опорная последовательность',
    Anomalies: 'Аномалии',
    'Audit access required': 'Требуется доступ к аудиту',
    'Audit chain': 'Цепочка аудита',
    'Audit event': 'Событие аудита',
    'Audit log': 'Журнал аудита',
    'Audit logs moved to the security audit center':
      'Журнал аудита перенесён в центр аудита безопасности',
    'Audit records': 'Записи аудита',
    'Audit records cleared': 'Записи аудита очищены',
    'Audit records exported': 'Записи аудита экспортированы',
    'Audit records older than this window are removed by the log cleanup task. 0 keeps every record.':
      'Записи аудита старше этого окна удаляются задачей очистки журналов. 0 сохраняет все записи.',
    'Authentication events': 'События аутентификации',
    Before: 'До',
    Blocked: 'Заблокировано',
    'Blocked requests were rejected by a request processing rule. Observed cases matched a rule that was configured to let them through.':
      'Заблокированные запросы отклонены правилом обработки. Наблюдаемые случаи совпали с правилом, настроенным на пропуск.',
    'Blocking, moderation and redaction rules are the request processing plugins. This view reports their status; change them on the Request processing page.':
      'Правила блокировки, модерации и маскирования — это плагины обработки запросов. Здесь показан только их статус; изменяйте их на странице обработки запросов.',
    CSV: 'CSV',
    Categories: 'Категории',
    'Change audit retention': 'Изменить срок хранения аудита',
    'Change type': 'Тип изменения',
    'Changed settings': 'Изменённые настройки',
    'Clear audit records': 'Очистить записи аудита',
    'Collapse {{name}}': 'Свернуть {{name}}',
    'Confirm your identity before changing how long audit records are kept.':
      'Подтвердите личность перед изменением срока хранения записей аудита.',
    'Confirm your identity before deleting every audit record.':
      'Подтвердите личность перед удалением всех записей аудита.',
    'Confirm your identity before exporting audit records.':
      'Подтвердите личность перед экспортом записей аудита.',
    'Copy message': 'Копировать сообщение',
    'Copy request ID': 'Копировать ID запроса',
    'Copy setting key': 'Копировать ключ настройки',
    'Copy whole request': 'Копировать весь запрос',
    Credential: 'Учётные данные',
    'Deletes every audit record and keeps one clear marker so the deletion itself stays auditable. This cannot be undone.':
      'Удаляет все записи аудита и оставляет один маркер очистки, чтобы само удаление было проверяемым. Отменить нельзя.',
    'Event ID': 'ID события',
    'Every audit record is deleted and a clear marker is kept. This cannot be undone.':
      'Все записи аудита будут удалены, маркер очистки сохранён. Отменить нельзя.',
    'Expand {{name}}': 'Развернуть {{name}}',
    'Export audit records': 'Экспортировать записи аудита',
    'Export failed': 'Не удалось экспортировать',
    'Failed to clear audit records': 'Не удалось очистить записи аудита',
    'Failed to load anomalies': 'Не удалось загрузить аномалии',
    'Failed to load audit record': 'Не удалось загрузить запись аудита',
    'Failed to load audit settings': 'Не удалось загрузить настройки аудита',
    'Failed to load authentication events':
      'Не удалось загрузить события аутентификации',
    'Failed to load interception records': 'Не удалось загрузить блокировки',
    'Failed to load request processing instances':
      'Не удалось загрузить экземпляры обработки запросов',
    'Failed to load sensitive changes': 'Не удалось загрузить важные изменения',
    'Failed to load the audit summary': 'Не удалось загрузить сводку аудита',
    'Failed to load the security overview':
      'Не удалось загрузить обзор безопасности',
    'Failed to update audit retention':
      'Не удалось обновить срок хранения аудита',
    'Filtered by date range': 'Отфильтровано по периоду',
    'First broken sequence': 'Первая разорванная последовательность',
    'First broken sequence {{first}}, missing up to {{missing}}':
      'Первая разорванная последовательность {{first}}, пропуск до {{missing}}',
    'Full details': 'Полные сведения',
    Generation: 'Поколение',
    'High risk': 'Высокий риск',
    'IP recording': 'Запись IP',
    'IP recording is a site policy set by an administrator. It cannot be changed here.':
      'Запись IP — это политика сайта, заданная администратором. Здесь её изменить нельзя.',
    'Interception category': 'Категория блокировки',
    'Interception log': 'Журнал блокировок',
    'JSON lines': 'Строки JSON',
    'Last 24 hours': 'Последние 24 часа',
    'Logs do not keep the caller IP. This is a site policy, not a user preference.':
      'Журналы не сохраняют IP вызывающей стороны. Это политика сайта, а не пользовательская настройка.',
    'Logs keep the caller IP of each request. This is a site policy, not a user preference.':
      'Журналы сохраняют IP вызывающей стороны каждого запроса. Это политика сайта, а не пользовательская настройка.',
    'Managed by the administrator': 'Управляется администратором',
    'Missing up to sequence': 'Пропуск до последовательности',
    'No IP activity in this period': 'За этот период активности IP нет',
    'No additional details recorded': 'Дополнительные сведения не записаны',
    'No anomalies detected in the last 30 days':
      'За последние 30 дней аномалий не обнаружено',
    'No audit records': 'Записей аудита нет',
    'No audit records in this period': 'За этот период записей аудита нет',
    'No authentication events in this period':
      'За этот период событий аутентификации нет',
    'No field matches the search': 'Нет полей, соответствующих поиску',
    'No high-risk events in this period':
      'За этот период событий высокого риска нет',
    'No interception records in this period': 'За этот период блокировок нет',
    'No message matches the search': 'Нет сообщений, соответствующих поиску',
    'No original request content was retained for this record':
      'Для этой записи исходное содержимое запроса не сохранено',
    'No repeated authentication failures': 'Повторных сбоев аутентификации нет',
    'No request processing instance for blocking, moderation or redaction is configured':
      'Не настроен экземпляр обработки запросов для блокировки, модерации или маскирования',
    'No sensitive changes in this period':
      'За этот период важных изменений нет',
    'No setting values were recorded for this change':
      'Для этого изменения значения настроек не записаны',
    'Not configured: {{plugins}}': 'Не настроено: {{plugins}}',
    'Not verified': 'Не проверено',
    Observed: 'Наблюдается',
    'Only a root administrator can change retention.':
      'Только главный администратор может изменить срок хранения.',
    'Only a root administrator can change the IP recording policy.':
      'Только главный администратор может изменить политику записи IP.',
    'Only a root administrator can clear audit records.':
      'Только главный администратор может очистить записи аудита.',
    'Open request processing': 'Открыть обработку запросов',
    'Open security audit': 'Открыть аудит безопасности',
    'Original request': 'Исходный запрос',
    'Payload size': 'Размер содержимого',
    'Raw request': 'Необработанный запрос',
    'Recent high-risk events': 'Недавние события высокого риска',
    'Repeated authentication failures': 'Повторные сбои аутентификации',
    'Request rule and review status': 'Правило запроса и статус проверки',
    'Retained sequence range': 'Сохранённый диапазон последовательностей',
    Retention: 'Срок хранения',
    'Retention updated': 'Срок хранения обновлён',
    'Risk control': 'Контроль рисков',
    'Role, credential and retention changes recorded in the audit log':
      'Изменения роли, учётных данных и срока хранения в журнале аудита',
    'Save retention': 'Сохранить срок хранения',
    'Search in request': 'Поиск в запросе',
    'Secret value changed; the value is not recorded':
      'Секретное значение изменено; значение не записывается',
    'Security audit': 'Аудит безопасности',
    'Security audit views': 'Представления аудита безопасности',
    'Sensitive changes': 'Важные изменения',
    'Sign-in': 'Вход',
    'Stored size': 'Размер хранения',
    'Suspect hit': 'Подозрительное совпадение',
    'The chain is missing rows up to sequence {{missing}}':
      'В цепочке не хватает строк до последовательности {{missing}}',
    'The chain is not verified for the current records.':
      'Цепочка не проверена для текущих записей.',
    'The complete record of this event': 'Полная запись этого события',
    'The first broken sequence is {{first}}':
      'Первая разорванная последовательность — {{first}}',
    'The security audit center shows the same audit records, with authentication, sensitive change, anomaly and retention views.':
      'Центр аудита безопасности показывает те же записи с представлениями аутентификации, важных изменений, аномалий и срока хранения.',
    'The stored request body is no longer available':
      'Сохранённое тело запроса больше недоступно',
    'This log database cannot verify the audit chain.':
      'Эта база журналов не может проверить цепочку аудита.',
    'Top IP addresses': 'Основные IP-адреса',
    'Totals start from {{date}}': 'Итоги с {{date}}',
    'Unknown model': 'Неизвестная модель',
    'Unusual sign-in, token and administrator activity in the last 30 days':
      'Необычная активность входа, токенов и администраторов за последние 30 дней',
    'Verified rows': 'Проверенные строки',
    'You need the audit read permission to open the security audit center.':
      'Для открытия центра аудита безопасности нужно право чтения аудита.',
    '{{blocked}} blocked · {{observed}} observed':
      '{{blocked}} заблокировано · {{observed}} наблюдается',
    '{{count}} cases': '{{count}} случаев',
    '{{count}} events': '{{count}} событий',
    '{{count}} events in the selected period':
      '{{count}} событий за выбранный период',
    '{{count}} failed': '{{count}} сбоев',
    '{{count}} failures': '{{count}} сбоев',
    '{{count}} matching records': '{{count}} подходящих записей',
    '{{count}} messages': '{{count}} сообщений',
    '{{count}} of {{total}} messages match':
      '{{count}} из {{total}} сообщений совпадают',
    '{{count}} records': '{{count}} записей',
    '{{count}} records deleted': 'Удалено записей: {{count}}',
    '{{enabled}} of {{total}} instances enabled':
      'Включено {{enabled}} из {{total}} экземпляров',
    '{{success}} succeeded · {{failure}} failed':
      '{{success}} успешно · {{failure}} сбоев',
    '{{count}} matches': 'Совпадений: {{count}}',
    '{{count}} matches in the raw request':
      'Совпадений в исходном запросе: {{count}}',
    '{{count}} usage logs were scanned': 'Просмотрено журналов: {{count}}',
    'Matched category': 'Совпавшая категория',
    'No match in the raw request': 'В исходном запросе совпадений нет',
    'Rule instance or plugin': 'Экземпляр правила или плагин',
    'The scan stopped at its limit, so the counts cover the newest records only.':
      'Просмотр остановлен на пределе, поэтому счётчики охватывают только самые новые записи.',
    'Automatic ban': 'Автоматическая блокировка',
    'Blocked keyword': 'Заблокированное слово',
    'Flagged after delivery': 'Отмечено после доставки',
    'Observed keyword': 'Наблюдаемое слово',
    'Previously flagged message': 'Ранее отмеченное сообщение',
    'Rejected by review': 'Отклонено проверкой',
    'Review failed': 'Проверка не удалась',
    'Reading the original request needs log read permission.':
      'Для чтения исходного запроса нужно разрешение на чтение журналов.',
  },
  vi: {
    'A request processing rule matched this request and was configured to let it through.':
      'Một quy tắc xử lý yêu cầu khớp với yêu cầu này và được cấu hình cho đi qua.',
    'API token': 'Mã thông báo API',
    'Accounts or IP addresses with several failed attempts in the selected period':
      'Tài khoản hoặc địa chỉ IP có nhiều lần thử thất bại trong khoảng đã chọn',
    Actor: 'Người thực hiện',
    After: 'Sau',
    'All audit records': 'Tất cả bản ghi kiểm toán',
    'All change types': 'Mọi loại thay đổi',
    'Allowed range: {{min}}–{{max}} days':
      'Phạm vi cho phép: {{min}}–{{max}} ngày',
    'Anchor sequence': 'Chuỗi neo',
    Anomalies: 'Bất thường',
    'Audit access required': 'Cần quyền truy cập kiểm toán',
    'Audit chain': 'Chuỗi kiểm toán',
    'Audit event': 'Sự kiện kiểm toán',
    'Audit log': 'Nhật ký kiểm toán',
    'Audit logs moved to the security audit center':
      'Nhật ký kiểm toán đã chuyển sang trung tâm kiểm toán bảo mật',
    'Audit records': 'Bản ghi kiểm toán',
    'Audit records cleared': 'Đã xóa bản ghi kiểm toán',
    'Audit records exported': 'Đã xuất bản ghi kiểm toán',
    'Audit records older than this window are removed by the log cleanup task. 0 keeps every record.':
      'Bản ghi kiểm toán cũ hơn khoảng này sẽ bị tác vụ dọn nhật ký xóa. 0 giữ lại toàn bộ.',
    'Authentication events': 'Sự kiện xác thực',
    Before: 'Trước',
    Blocked: 'Đã chặn',
    'Blocked requests were rejected by a request processing rule. Observed cases matched a rule that was configured to let them through.':
      'Yêu cầu bị chặn đã bị quy tắc xử lý yêu cầu từ chối. Trường hợp đang quan sát khớp với quy tắc được cấu hình cho đi qua.',
    'Blocking, moderation and redaction rules are the request processing plugins. This view reports their status; change them on the Request processing page.':
      'Quy tắc chặn, kiểm duyệt và che dữ liệu là các plugin xử lý yêu cầu. Chế độ xem này chỉ báo trạng thái; hãy sửa chúng ở trang Xử lý yêu cầu.',
    CSV: 'CSV',
    Categories: 'Phân loại',
    'Change audit retention': 'Đổi thời hạn lưu kiểm toán',
    'Change type': 'Loại thay đổi',
    'Changed settings': 'Cài đặt đã đổi',
    'Clear audit records': 'Xóa bản ghi kiểm toán',
    'Collapse {{name}}': 'Thu gọn {{name}}',
    'Confirm your identity before changing how long audit records are kept.':
      'Xác nhận danh tính trước khi đổi thời gian lưu bản ghi kiểm toán.',
    'Confirm your identity before deleting every audit record.':
      'Xác nhận danh tính trước khi xóa toàn bộ bản ghi kiểm toán.',
    'Confirm your identity before exporting audit records.':
      'Xác nhận danh tính trước khi xuất bản ghi kiểm toán.',
    'Copy message': 'Sao chép tin nhắn',
    'Copy request ID': 'Sao chép ID yêu cầu',
    'Copy setting key': 'Sao chép khóa cài đặt',
    'Copy whole request': 'Sao chép toàn bộ yêu cầu',
    Credential: 'Thông tin xác thực',
    'Deletes every audit record and keeps one clear marker so the deletion itself stays auditable. This cannot be undone.':
      'Xóa toàn bộ bản ghi kiểm toán và giữ một dấu xóa để chính việc xóa vẫn kiểm toán được. Không thể hoàn tác.',
    'Event ID': 'ID sự kiện',
    'Every audit record is deleted and a clear marker is kept. This cannot be undone.':
      'Toàn bộ bản ghi kiểm toán sẽ bị xóa và giữ một dấu xóa. Không thể hoàn tác.',
    'Expand {{name}}': 'Mở rộng {{name}}',
    'Export audit records': 'Xuất bản ghi kiểm toán',
    'Export failed': 'Xuất thất bại',
    'Failed to clear audit records': 'Xóa bản ghi kiểm toán thất bại',
    'Failed to load anomalies': 'Tải bất thường thất bại',
    'Failed to load audit record': 'Tải bản ghi kiểm toán thất bại',
    'Failed to load audit settings': 'Tải cài đặt kiểm toán thất bại',
    'Failed to load authentication events': 'Tải sự kiện xác thực thất bại',
    'Failed to load interception records': 'Tải bản ghi chặn thất bại',
    'Failed to load request processing instances':
      'Tải phiên bản xử lý yêu cầu thất bại',
    'Failed to load sensitive changes': 'Tải thay đổi nhạy cảm thất bại',
    'Failed to load the audit summary': 'Tải tóm tắt kiểm toán thất bại',
    'Failed to load the security overview': 'Tải tổng quan bảo mật thất bại',
    'Failed to update audit retention':
      'Cập nhật thời hạn lưu kiểm toán thất bại',
    'Filtered by date range': 'Đã lọc theo khoảng thời gian',
    'First broken sequence': 'Chuỗi bị đứt đầu tiên',
    'First broken sequence {{first}}, missing up to {{missing}}':
      'Chuỗi bị đứt đầu tiên {{first}}, thiếu đến {{missing}}',
    'Full details': 'Chi tiết đầy đủ',
    Generation: 'Thế hệ',
    'High risk': 'Rủi ro cao',
    'IP recording': 'Ghi IP',
    'IP recording is a site policy set by an administrator. It cannot be changed here.':
      'Ghi IP là chính sách của site do quản trị viên đặt. Không thể đổi tại đây.',
    'Interception category': 'Phân loại chặn',
    'Interception log': 'Nhật ký chặn',
    'JSON lines': 'Dòng JSON',
    'Last 24 hours': '24 giờ qua',
    'Logs do not keep the caller IP. This is a site policy, not a user preference.':
      'Nhật ký không lưu IP của bên gọi. Đây là chính sách của site, không phải tùy chọn người dùng.',
    'Logs keep the caller IP of each request. This is a site policy, not a user preference.':
      'Nhật ký lưu IP của bên gọi cho mỗi yêu cầu. Đây là chính sách của site, không phải tùy chọn người dùng.',
    'Managed by the administrator': 'Do quản trị viên quản lý',
    'Missing up to sequence': 'Thiếu đến số thứ tự',
    'No IP activity in this period': 'Không có hoạt động IP trong khoảng này',
    'No additional details recorded': 'Không có chi tiết bổ sung nào được ghi',
    'No anomalies detected in the last 30 days':
      'Không phát hiện bất thường trong 30 ngày',
    'No audit records': 'Không có bản ghi kiểm toán',
    'No audit records in this period':
      'Không có bản ghi kiểm toán trong khoảng này',
    'No authentication events in this period':
      'Không có sự kiện xác thực trong khoảng này',
    'No field matches the search': 'Không có trường nào khớp tìm kiếm',
    'No high-risk events in this period':
      'Không có sự kiện rủi ro cao trong khoảng này',
    'No interception records in this period':
      'Không có bản ghi chặn trong khoảng này',
    'No message matches the search': 'Không có tin nhắn nào khớp tìm kiếm',
    'No original request content was retained for this record':
      'Bản ghi này không giữ nội dung yêu cầu gốc',
    'No repeated authentication failures': 'Không có lỗi xác thực lặp lại',
    'No request processing instance for blocking, moderation or redaction is configured':
      'Chưa cấu hình phiên bản xử lý yêu cầu cho chặn, kiểm duyệt hoặc che dữ liệu',
    'No sensitive changes in this period':
      'Không có thay đổi nhạy cảm trong khoảng này',
    'No setting values were recorded for this change':
      'Không có giá trị cài đặt nào được ghi cho thay đổi này',
    'Not configured: {{plugins}}': 'Chưa cấu hình: {{plugins}}',
    'Not verified': 'Chưa xác minh',
    Observed: 'Đang quan sát',
    'Only a root administrator can change retention.':
      'Chỉ quản trị viên gốc mới đổi được thời hạn lưu.',
    'Only a root administrator can change the IP recording policy.':
      'Chỉ quản trị viên gốc mới đổi được chính sách ghi IP.',
    'Only a root administrator can clear audit records.':
      'Chỉ quản trị viên gốc mới xóa được bản ghi kiểm toán.',
    'Open request processing': 'Mở xử lý yêu cầu',
    'Open security audit': 'Mở kiểm toán bảo mật',
    'Original request': 'Yêu cầu gốc',
    'Payload size': 'Kích thước nội dung',
    'Raw request': 'Yêu cầu thô',
    'Recent high-risk events': 'Sự kiện rủi ro cao gần đây',
    'Repeated authentication failures': 'Lỗi xác thực lặp lại',
    'Request rule and review status': 'Quy tắc yêu cầu và trạng thái duyệt',
    'Retained sequence range': 'Phạm vi số thứ tự được giữ',
    Retention: 'Thời hạn lưu',
    'Retention updated': 'Đã cập nhật thời hạn lưu',
    'Risk control': 'Kiểm soát rủi ro',
    'Role, credential and retention changes recorded in the audit log':
      'Thay đổi vai trò, thông tin xác thực và thời hạn lưu được ghi trong nhật ký kiểm toán',
    'Save retention': 'Lưu thời hạn',
    'Search in request': 'Tìm trong yêu cầu',
    'Secret value changed; the value is not recorded':
      'Giá trị bí mật đã đổi; giá trị không được ghi lại',
    'Security audit': 'Kiểm toán bảo mật',
    'Security audit views': 'Chế độ xem kiểm toán bảo mật',
    'Sensitive changes': 'Thay đổi nhạy cảm',
    'Sign-in': 'Đăng nhập',
    'Stored size': 'Kích thước lưu',
    'Suspect hit': 'Khớp đáng ngờ',
    'The chain is missing rows up to sequence {{missing}}':
      'Chuỗi thiếu các dòng đến số thứ tự {{missing}}',
    'The chain is not verified for the current records.':
      'Chuỗi chưa được xác minh cho các bản ghi hiện tại.',
    'The complete record of this event': 'Bản ghi đầy đủ của sự kiện này',
    'The first broken sequence is {{first}}':
      'Chuỗi bị đứt đầu tiên là {{first}}',
    'The security audit center shows the same audit records, with authentication, sensitive change, anomaly and retention views.':
      'Trung tâm kiểm toán bảo mật hiển thị cùng các bản ghi kiểm toán, kèm chế độ xem xác thực, thay đổi nhạy cảm, bất thường và thời hạn lưu.',
    'The stored request body is no longer available':
      'Nội dung yêu cầu đã lưu không còn khả dụng',
    'This log database cannot verify the audit chain.':
      'Cơ sở dữ liệu nhật ký này không xác minh được chuỗi kiểm toán.',
    'Top IP addresses': 'Địa chỉ IP hàng đầu',
    'Totals start from {{date}}': 'Tổng bắt đầu từ {{date}}',
    'Unknown model': 'Mô hình không rõ',
    'Unusual sign-in, token and administrator activity in the last 30 days':
      'Hoạt động đăng nhập, mã thông báo và quản trị bất thường trong 30 ngày',
    'Verified rows': 'Số dòng đã xác minh',
    'You need the audit read permission to open the security audit center.':
      'Bạn cần quyền đọc kiểm toán để mở trung tâm kiểm toán bảo mật.',
    '{{blocked}} blocked · {{observed}} observed':
      '{{blocked}} đã chặn · {{observed}} đang quan sát',
    '{{count}} cases': '{{count}} trường hợp',
    '{{count}} events': '{{count}} sự kiện',
    '{{count}} events in the selected period':
      '{{count}} sự kiện trong khoảng đã chọn',
    '{{count}} failed': '{{count}} lần thất bại',
    '{{count}} failures': '{{count}} lần thất bại',
    '{{count}} matching records': '{{count}} bản ghi khớp',
    '{{count}} messages': '{{count}} tin nhắn',
    '{{count}} of {{total}} messages match':
      '{{count}} trên {{total}} tin nhắn khớp',
    '{{count}} records': '{{count}} bản ghi',
    '{{count}} records deleted': 'Đã xóa {{count}} bản ghi',
    '{{enabled}} of {{total}} instances enabled':
      '{{enabled}} trên {{total}} phiên bản được bật',
    '{{success}} succeeded · {{failure}} failed':
      '{{success}} thành công · {{failure}} thất bại',
    '{{count}} matches': '{{count}} kết quả khớp',
    '{{count}} matches in the raw request':
      '{{count}} kết quả khớp trong yêu cầu thô',
    '{{count}} usage logs were scanned': 'Đã quét {{count}} nhật ký sử dụng',
    'Matched category': 'Danh mục khớp',
    'No match in the raw request': 'Không có kết quả khớp trong yêu cầu thô',
    'Rule instance or plugin': 'Phiên bản quy tắc hoặc plugin',
    'The scan stopped at its limit, so the counts cover the newest records only.':
      'Quá trình quét dừng ở giới hạn nên số liệu chỉ tính các bản ghi mới nhất.',
    'Automatic ban': 'Tự động khóa',
    'Blocked keyword': 'Từ khóa bị chặn',
    'Flagged after delivery': 'Bị đánh dấu sau khi gửi',
    'Observed keyword': 'Từ khóa được theo dõi',
    'Previously flagged message': 'Tin nhắn từng bị đánh dấu',
    'Rejected by review': 'Bị kiểm duyệt từ chối',
    'Review failed': 'Kiểm duyệt thất bại',
    'Reading the original request needs log read permission.':
      'Cần quyền đọc nhật ký để xem yêu cầu gốc.',
  },
}

// Reviewed security-center runtime, shared viewer and refresh copy.
// Keep the tuple order explicit so every supported locale is populated.
const auditRuntimeCopy = {
  'Audit retention': [
    '审计保留期',
    '稽核保留期',
    'Conservation des audits',
    '監査保持期間',
    'Хранение аудита',
    'Thời hạn lưu kiểm toán',
  ],
  'Automatic ban is off until an operator enables it. Only confirmed violations count toward the threshold; suspicion alone never bans an account.':
    [
      '自动封禁由管理员启用后生效。仅已确认的违规计入阈值，疑似行为不会直接封禁账号。',
      '自動封鎖由管理員啟用後生效。僅已確認的違規計入門檻，疑似行為不會直接封鎖帳號。',
      'Le bannissement automatique reste désactivé avant son activation. Seules les infractions confirmées comptent ; un soupçon ne suffit pas.',
      '自動停止は管理者が有効にするまで無効です。確認済みの違反だけを数え、疑いだけでアカウントを停止しません。',
      'Автоблокировка выключена до включения оператором. Учитываются только подтверждённые нарушения; одного подозрения недостаточно.',
      'Tự động khóa chỉ hoạt động khi quản trị viên bật. Chỉ vi phạm đã xác nhận được tính; nghi vấn không đủ để khóa tài khoản.',
    ],
  'Available once the audited unban endpoint is released': [
    '审计解封接口上线后可用',
    '稽核解封介面上線後可用',
    'Disponible après publication du déblocage audité',
    '監査付き解除 API の公開後に利用可能',
    'Доступно после выпуска API разблокировки с аудитом',
    'Khả dụng khi API mở khóa có kiểm toán được phát hành',
  ],
  'Background review runtime': [
    '后台审核运行状态',
    '背景審核執行狀態',
    'État de la revue en arrière-plan',
    'バックグラウンド審査の稼働状況',
    'Состояние фоновой проверки',
    'Trạng thái kiểm duyệt nền',
  ],
  'Banned accounts': [
    '已封禁账号',
    '已封鎖帳號',
    'Comptes bannis',
    '停止済みアカウント',
    'Заблокированные аккаунты',
    'Tài khoản bị khóa',
  ],
  'CPU below threshold': [
    'CPU 低于阈值',
    'CPU 低於門檻',
    'CPU sous le seuil',
    'CPU はしきい値未満',
    'CPU ниже порога',
    'CPU dưới ngưỡng',
  ],
  'CPU {{usage}}% of {{threshold}}%': [
    'CPU {{usage}}%，阈值 {{threshold}}%',
    'CPU {{usage}}%，門檻 {{threshold}}%',
    'CPU {{usage}} %, seuil {{threshold}} %',
    'CPU {{usage}}%、しきい値 {{threshold}}%',
    'CPU {{usage}} %, порог {{threshold}} %',
    'CPU {{usage}}%, ngưỡng {{threshold}}%',
  ],
  'Failed to load risk control status': [
    '加载风控状态失败',
    '載入風控狀態失敗',
    'Échec du chargement du contrôle des risques',
    'リスク管理状態の読み込みに失敗しました',
    'Не удалось загрузить состояние контроля рисков',
    'Không tải được trạng thái kiểm soát rủi ro',
  ],
  'Hit and non-hit retention belong to the request processing instance. Expiring these records never deletes a signed audit row.':
    [
      '命中和未命中记录的保留期由请求处理实例管理。清理这些记录不会删除已签名的审计记录。',
      '命中與未命中記錄的保留期由請求處理實例管理。清理這些記錄不會刪除已簽署的稽核記錄。',
      'La conservation des résultats relève de l’instance de traitement. Leur expiration ne supprime aucune ligne d’audit signée.',
      '一致・不一致記録の保持期間はリクエスト処理インスタンスが管理します。期限切れでも署名済み監査行は削除しません。',
      'Срок хранения результатов задаётся экземпляром обработки. Их истечение не удаляет подписанные записи аудита.',
      'Phiên bản xử lý yêu cầu quản lý thời hạn lưu kết quả khớp và không khớp. Hết hạn không xóa bản ghi kiểm toán đã ký.',
    ],
  'Hit retention': [
    '命中记录保留期',
    '命中記錄保留期',
    'Conservation des correspondances',
    '一致記録の保持期間',
    'Хранение совпадений',
    'Lưu kết quả khớp',
  ],
  'JSON tree': [
    'JSON 树',
    'JSON 樹',
    'Arbre JSON',
    'JSON ツリー',
    'Дерево JSON',
    'Cây JSON',
  ],
  'No account has accumulated suspicion in this window.': [
    '此时段内没有账号累计疑似分数。',
    '此時段內沒有帳號累積疑似分數。',
    'Aucun compte n’a accumulé de soupçons sur cette période.',
    'この期間に疑いスコアが蓄積したアカウントはありません。',
    'За этот период ни один аккаунт не набрал баллы подозрений.',
    'Không có tài khoản tích lũy điểm nghi vấn trong khoảng này.',
  ],
  'No account is banned by automatic review.': [
    '没有账号因自动审核被封禁。',
    '沒有帳號因自動審核被封鎖。',
    'Aucun compte banni par la revue automatique.',
    '自動審査で停止されたアカウントはありません。',
    'Нет аккаунтов, заблокированных автоматической проверкой.',
    'Không có tài khoản bị kiểm duyệt tự động khóa.',
  ],
  'No session turns': [
    '没有会话轮次',
    '沒有工作階段輪次',
    'Aucun tour de session',
    'セッションのターンがありません',
    'Нет ходов сессии',
    'Không có lượt trong phiên',
  ],
  'Non-hit retention': [
    '未命中记录保留期',
    '未命中記錄保留期',
    'Conservation sans correspondance',
    '不一致記録の保持期間',
    'Хранение без совпадений',
    'Lưu kết quả không khớp',
  ],
  On: ['开启', '開啟', 'Activé', 'オン', 'Вкл.', 'Bật'],
  'Only confirmed violations count toward the threshold; suspicion alone never bans an account.':
    [
      '仅已确认的违规计入阈值，疑似行为不会直接封禁账号。',
      '僅已確認的違規計入門檻，疑似行為不會直接封鎖帳號。',
      'Seules les infractions confirmées comptent ; un soupçon ne suffit pas pour bannir un compte.',
      '確認済みの違反だけを数え、疑いだけでアカウントを停止しません。',
      'Учитываются только подтверждённые нарушения; одного подозрения недостаточно для блокировки.',
      'Chỉ vi phạm đã xác nhận được tính; nghi vấn không đủ để khóa tài khoản.',
    ],
  'Paused: CPU above threshold': [
    '已暂停：CPU 高于阈值',
    '已暫停：CPU 高於門檻',
    'En pause : CPU au-dessus du seuil',
    '一時停止：CPU がしきい値超過',
    'Приостановлено: CPU выше порога',
    'Tạm dừng: CPU vượt ngưỡng',
  ],
  Queue: ['队列', '佇列', 'File d’attente', 'キュー', 'Очередь', 'Hàng đợi'],
  Raw: ['原文', '原文', 'Brut', '生データ', 'Исходный вид', 'Dạng thô'],
  'Record non-hits': [
    '记录未命中请求',
    '記錄未命中請求',
    'Enregistrer les non-correspondances',
    '不一致も記録',
    'Записывать без совпадений',
    'Ghi yêu cầu không khớp',
  ],
  Reused: [
    '已复用',
    '已重用',
    'Réutilisé',
    '再利用',
    'Повторное использование',
    'Đã tái sử dụng',
  ],
  'Review record retention': [
    '审核记录保留期',
    '審核記錄保留期',
    'Conservation des revues',
    '審査記録の保持期間',
    'Хранение записей проверки',
    'Lưu bản ghi kiểm duyệt',
  ],
  'Runtime interface is not supported by this server.': [
    '此服务器不支持运行状态接口。',
    '此伺服器不支援執行狀態介面。',
    'Ce serveur ne prend pas en charge l’interface d’exécution.',
    'このサーバーは稼働状況 API に対応していません。',
    'Этот сервер не поддерживает API состояния выполнения.',
    'Máy chủ này không hỗ trợ API trạng thái chạy.',
  ],
  'Score {{score}}': [
    '分数 {{score}}',
    '分數 {{score}}',
    'Score {{score}}',
    'スコア {{score}}',
    'Баллы {{score}}',
    'Điểm {{score}}',
  ],
  'Suspicion accumulates from flagged turns over the window. It is evidence for review, not a ban decision.':
    [
      '疑似分数根据时段内被标记的轮次累计，用作审核依据，不代表封禁决定。',
      '疑似分數根據時段內被標記的輪次累積，用作審核依據，不代表封鎖決定。',
      'Les soupçons s’accumulent à partir des tours signalés. Ils servent de preuve à examiner, pas de décision de bannissement.',
      '疑いスコアは期間内のフラグ付きターンから蓄積します。審査の資料であり、停止の決定ではありません。',
      'Баллы подозрений накапливаются по отмеченным ходам за период. Это основание для проверки, а не решение о блокировке.',
      'Điểm nghi vấn tích lũy từ lượt bị đánh dấu trong khoảng này. Đây là bằng chứng để xem xét, không phải quyết định khóa.',
    ],
  'Suspicion scores': [
    '疑似分数',
    '疑似分數',
    'Scores de suspicion',
    '疑いスコア',
    'Баллы подозрений',
    'Điểm nghi vấn',
  ],
  'The background reviewer pauses while gateway CPU is above its threshold and never delays relay requests.':
    [
      '网关 CPU 超过阈值时后台审核会暂停，不会延迟转发请求。',
      '閘道 CPU 超過門檻時背景審核會暫停，不會延遲轉送請求。',
      'La revue se suspend lorsque le CPU dépasse le seuil et ne retarde jamais les requêtes relayées.',
      'ゲートウェイの CPU がしきい値を超えるとバックグラウンド審査を停止し、リレー要求を遅延させません。',
      'Фоновая проверка приостанавливается при превышении порога CPU и не задерживает запросы шлюза.',
      'Kiểm duyệt nền tạm dừng khi CPU cổng vượt ngưỡng và không làm chậm yêu cầu chuyển tiếp.',
    ],
  Turn: ['轮次', '輪次', 'Tour', 'ターン', 'Ход', 'Lượt'],
  Unban: [
    '解封',
    '解除封鎖',
    'Débannir',
    '停止解除',
    'Разблокировать',
    'Mở khóa',
  ],
  'Unban is a root action and needs re-authentication. It stays disabled until the audited endpoint is available.':
    [
      '解封仅限超级管理员且需要重新验证身份。审计接口可用前保持禁用。',
      '解除封鎖僅限超級管理員且需要重新驗證身分。稽核介面可用前保持停用。',
      'Le déblocage est réservé à root et exige une réauthentification. Il reste désactivé tant que l’API auditée est indisponible.',
      '停止解除は root に限定し、再認証が必要です。監査付き API が利用可能になるまで無効です。',
      'Разблокировка доступна только root и требует повторной аутентификации. Действие выключено до готовности API с аудитом.',
      'Chỉ root được mở khóa và phải xác thực lại. Chức năng bị tắt cho đến khi API có kiểm toán khả dụng.',
    ],
  Workers: [
    '工作线程',
    '工作執行緒',
    'Workers',
    'ワーカー',
    'Обработчики',
    'Luồng xử lý',
  ],
  '{{active}} of {{total}}': [
    '{{active}} / {{total}}',
    '{{active}} / {{total}}',
    '{{active}} sur {{total}}',
    '{{total}} 中 {{active}}',
    '{{active}} из {{total}}',
    '{{active}} / {{total}}',
  ],
  '{{count}} confirmed': [
    '已确认 {{count}} 次',
    '已確認 {{count}} 次',
    '{{count}} confirmés',
    '確認済み {{count}} 件',
    'Подтверждено: {{count}}',
    '{{count}} đã xác nhận',
  ],
  '{{count}} confirmed violations': [
    '{{count}} 次已确认违规',
    '{{count}} 次已確認違規',
    '{{count}} infractions confirmées',
    '確認済み違反 {{count}} 件',
    'Подтверждённых нарушений: {{count}}',
    '{{count}} vi phạm đã xác nhận',
  ],
  '{{count}} confirmed violations within {{window}}': [
    '{{window}}内 {{count}} 次已确认违规',
    '{{window}}內 {{count}} 次已確認違規',
    '{{count}} infractions confirmées en {{window}}',
    '{{window}}で確認済み違反 {{count}} 件',
    '{{count}} подтверждённых нарушений за {{window}}',
    '{{count}} vi phạm đã xác nhận trong {{window}}',
  ],
  '{{count}} days': [
    '{{count}} 天',
    '{{count}} 天',
    '{{count}} jours',
    '{{count}} 日',
    '{{count}} дн.',
    '{{count}} ngày',
  ],
  '{{depth}} of {{capacity}}': [
    '{{depth}} / {{capacity}}',
    '{{depth}} / {{capacity}}',
    '{{depth}} sur {{capacity}}',
    '{{capacity}} 中 {{depth}}',
    '{{depth}} из {{capacity}}',
    '{{depth}} / {{capacity}}',
  ],
  'Failed to load session content': [
    '加载会话内容失败',
    '載入工作階段內容失敗',
    'Échec du chargement de la session',
    'セッション内容の読み込みに失敗しました',
    'Не удалось загрузить содержимое сессии',
    'Không tải được nội dung phiên',
  ],
}
for (const [key, values] of Object.entries(auditRuntimeCopy)) {
  securityAuditTranslations.en[key] = key
  for (const [index, locale] of [
    'zh',
    'zh-TW',
    'fr',
    'ja',
    'ru',
    'vi',
  ].entries()) {
    securityAuditTranslations[locale][key] = values[index]
  }
}

for (const [locale, translations] of Object.entries(
  securityAuditTranslations
)) {
  Object.assign(newKeys[locale], translations)
}

// Channel site check-in: binding an authorized account to a channel requires a
// fresh step-up proof for that exact account before the status request.
const channelCheckinBindTranslations = {
  en: {
    'Verify to bind the site account': 'Verify to bind the site account',
    'Use Passkey or 2FA to confirm your identity before binding this account to the channel.':
      'Use Passkey or 2FA to confirm your identity before binding this account to the channel.',
  },
  zh: {
    'Verify to bind the site account': '验证后绑定站点账号',
    'Use Passkey or 2FA to confirm your identity before binding this account to the channel.':
      '请使用 Passkey 或双重身份验证确认身份后再将此账号绑定到渠道。',
  },
  'zh-TW': {
    'Verify to bind the site account': '驗證後綁定站點帳號',
    'Use Passkey or 2FA to confirm your identity before binding this account to the channel.':
      '請使用 Passkey 或雙重身份驗證確認身份後再將此帳號綁定到渠道。',
  },
  fr: {
    'Verify to bind the site account': 'Vérifier pour lier le compte du site',
    'Use Passkey or 2FA to confirm your identity before binding this account to the channel.':
      'Utilisez une Passkey ou la 2FA pour confirmer votre identité avant de lier ce compte au canal.',
  },
  ja: {
    'Verify to bind the site account': '認証してサイトアカウントを紐付け',
    'Use Passkey or 2FA to confirm your identity before binding this account to the channel.':
      'このアカウントをチャネルに紐付ける前に、Passkey または 2FA で本人確認を行ってください。',
  },
  ru: {
    'Verify to bind the site account':
      'Подтвердить для привязки аккаунта сайта',
    'Use Passkey or 2FA to confirm your identity before binding this account to the channel.':
      'Подтвердите личность с помощью Passkey или 2FA перед привязкой этого аккаунта к каналу.',
  },
  vi: {
    'Verify to bind the site account': 'Xác minh để liên kết tài khoản trang',
    'Use Passkey or 2FA to confirm your identity before binding this account to the channel.':
      'Hãy dùng Passkey hoặc 2FA để xác nhận danh tính trước khi liên kết tài khoản này với kênh.',
  },
}

for (const [locale, translations] of Object.entries(
  channelCheckinBindTranslations
)) {
  Object.assign(newKeys[locale], translations)
}

const modelKeyGlobalApplyTranslations = {
  en: {
    'Apply to global': 'Apply to global',
    'Apply to global?': 'Apply to global?',
    'Overwrites the Key order, priority and weight for every group of {{model}}. Each group keeps its own access permissions; Keys missing from this group keep their original global settings.':
      'Overwrites the Key order, priority and weight for every group of {{model}}. Each group keeps its own access permissions; Keys missing from this group keep their original global settings.',
    'Failed to load the global Key routing':
      'Failed to load the global Key routing',
  },
  zh: {
    'Apply to global': '应用到全局',
    'Apply to global?': '应用到全局？',
    'Overwrites the Key order, priority and weight for every group of {{model}}. Each group keeps its own access permissions; Keys missing from this group keep their original global settings.':
      '将覆盖 {{model}} 所有分组的 Key 顺序、优先级和权重。各分组仍按自己的访问权限过滤；当前分组没有的 Key 保留原全局设置。',
    'Failed to load the global Key routing': '全局 Key 路由加载失败',
  },
  'zh-TW': {
    'Apply to global': '套用到全域',
    'Apply to global?': '套用到全域？',
    'Overwrites the Key order, priority and weight for every group of {{model}}. Each group keeps its own access permissions; Keys missing from this group keep their original global settings.':
      '將覆寫 {{model}} 所有群組的 Key 順序、優先級和權重。各群組仍依自己的存取權限篩選；目前群組沒有的 Key 保留原全域設定。',
    'Failed to load the global Key routing': '全域 Key 路由載入失敗',
  },
  fr: {
    'Apply to global': 'Appliquer au global',
    'Apply to global?': 'Appliquer au global ?',
    'Overwrites the Key order, priority and weight for every group of {{model}}. Each group keeps its own access permissions; Keys missing from this group keep their original global settings.':
      'Écrase l’ordre, la priorité et le poids des Keys pour tous les groupes de {{model}}. Chaque groupe conserve ses propres permissions d’accès ; les Keys absentes de ce groupe gardent leurs paramètres globaux d’origine.',
    'Failed to load the global Key routing':
      'Échec du chargement du routage global des Keys',
  },
  ja: {
    'Apply to global': 'グローバルに適用',
    'Apply to global?': 'グローバルに適用しますか？',
    'Overwrites the Key order, priority and weight for every group of {{model}}. Each group keeps its own access permissions; Keys missing from this group keep their original global settings.':
      '{{model}} の全グループの Key 順序、優先度、重みを上書きします。各グループは独自のアクセス権限を保持し、このグループにない Key は元のグローバル設定を維持します。',
    'Failed to load the global Key routing':
      'グローバル Key ルーティングの読み込みに失敗しました',
  },
  ru: {
    'Apply to global': 'Применить глобально',
    'Apply to global?': 'Применить глобально?',
    'Overwrites the Key order, priority and weight for every group of {{model}}. Each group keeps its own access permissions; Keys missing from this group keep their original global settings.':
      'Перезаписывает порядок, приоритет и вес Keys для всех групп модели {{model}}. Каждая группа сохраняет собственные права доступа; Keys, отсутствующие в этой группе, сохраняют исходные глобальные настройки.',
    'Failed to load the global Key routing':
      'Не удалось загрузить глобальную маршрутизацию Keys',
  },
  vi: {
    'Apply to global': 'Áp dụng cho toàn cục',
    'Apply to global?': 'Áp dụng cho toàn cục?',
    'Overwrites the Key order, priority and weight for every group of {{model}}. Each group keeps its own access permissions; Keys missing from this group keep their original global settings.':
      'Ghi đè thứ tự, độ ưu tiên và trọng số của Key cho mọi nhóm của {{model}}. Mỗi nhóm vẫn giữ quyền truy cập riêng; các Key không có trong nhóm này giữ nguyên thiết lập toàn cục ban đầu.',
    'Failed to load the global Key routing':
      'Tải routing Key toàn cục thất bại',
  },
}

for (const [locale, translations] of Object.entries(
  modelKeyGlobalApplyTranslations
)) {
  Object.assign(newKeys[locale], translations)
}

const cnbCreateTranslations = {
  en: {
    'CNB API key': 'CNB API key',
    'CNB token': 'CNB token',
    'Generate registration token': 'Generate registration token',
    'Invalid organization name': 'Invalid organization name',
    'Invalid repository': 'Invalid repository',
    'Leave the CNB API key empty to keep the saved value':
      'Leave the CNB API key empty to keep the saved value',
    Organization: 'Organization',
    'Organization name is required': 'Organization name is required',
    'CNB organizations always connect with an API Key':
      'CNB organizations always connect with an API Key',
    'Optional: the workspace enrols itself at POST /api/account/cnb/register with the X-Reg-Token header.':
      'Optional: the workspace enrols itself at POST /api/account/cnb/register with the X-Reg-Token header.',
  },
  zh: {
    'CNB API key': 'CNB API 密钥',
    'CNB token': 'CNB 令牌',
    'Generate registration token': '生成注册令牌',
    'Invalid organization name': '组织名称无效',
    'Invalid repository': '仓库名称无效',
    'Leave the CNB API key empty to keep the saved value':
      '留空则保留已保存的 CNB API 密钥',
    Organization: '组织',
    'Organization name is required': '请填写组织名称',
    'CNB organizations always connect with an API Key':
      'CNB 组织固定使用 API 密钥连接',
    'Optional: the workspace enrols itself at POST /api/account/cnb/register with the X-Reg-Token header.':
      '选填：工作区将携带 X-Reg-Token 请求头调用 POST /api/account/cnb/register 完成自注册。',
  },
  'zh-TW': {
    'CNB API key': 'CNB API 金鑰',
    'CNB token': 'CNB 權杖',
    'Generate registration token': '產生註冊權杖',
    'Invalid organization name': '組織名稱無效',
    'Invalid repository': '存放庫名稱無效',
    'Leave the CNB API key empty to keep the saved value':
      '留空則保留已儲存的 CNB API 金鑰',
    Organization: '組織',
    'Organization name is required': '請填寫組織名稱',
    'CNB organizations always connect with an API Key':
      'CNB 組織固定使用 API 金鑰連線',
    'Optional: the workspace enrols itself at POST /api/account/cnb/register with the X-Reg-Token header.':
      '選填：工作區將攜帶 X-Reg-Token 標頭呼叫 POST /api/account/cnb/register 完成自動註冊。',
  },
  fr: {
    'CNB API key': 'Clé API CNB',
    'CNB token': 'Jeton CNB',
    'Generate registration token': 'Générer un jeton d’inscription',
    'Invalid organization name': 'Nom d’organisation invalide',
    'Invalid repository': 'Dépôt invalide',
    'Leave the CNB API key empty to keep the saved value':
      'Laissez la clé API CNB vide pour conserver la valeur enregistrée',
    Organization: 'Organisation',
    'Organization name is required': 'Le nom de l’organisation est obligatoire',
    'CNB organizations always connect with an API Key':
      'Les organisations CNB se connectent toujours avec une clé API',
    'Optional: the workspace enrols itself at POST /api/account/cnb/register with the X-Reg-Token header.':
      'Facultatif : l’espace de travail s’enregistre via POST /api/account/cnb/register avec l’en-tête X-Reg-Token.',
  },
  ja: {
    'CNB API key': 'CNB API キー',
    'CNB token': 'CNB トークン',
    'Generate registration token': '登録トークンを生成',
    'Invalid organization name': '組織名が無効です',
    'Invalid repository': 'リポジトリが無効です',
    'Leave the CNB API key empty to keep the saved value':
      '保存済みの値を維持するには CNB API キーを空のままにしてください',
    Organization: '組織',
    'Organization name is required': '組織名は必須です',
    'CNB organizations always connect with an API Key':
      'CNB 組織は常に API キーで接続します',
    'Optional: the workspace enrols itself at POST /api/account/cnb/register with the X-Reg-Token header.':
      '任意：ワークスペースは X-Reg-Token ヘッダーを付けて POST /api/account/cnb/register に自動登録します。',
  },
  ru: {
    'CNB API key': 'API-ключ CNB',
    'CNB token': 'Токен CNB',
    'Generate registration token': 'Сгенерировать токен регистрации',
    'Invalid organization name': 'Некорректное имя организации',
    'Invalid repository': 'Некорректный репозиторий',
    'Leave the CNB API key empty to keep the saved value':
      'Оставьте API-ключ CNB пустым, чтобы сохранить текущее значение',
    Organization: 'Организация',
    'Organization name is required': 'Укажите название организации',
    'CNB organizations always connect with an API Key':
      'Организации CNB всегда подключаются по API-ключу',
    'Optional: the workspace enrols itself at POST /api/account/cnb/register with the X-Reg-Token header.':
      'Необязательно: рабочая среда сама регистрируется через POST /api/account/cnb/register с заголовком X-Reg-Token.',
  },
  vi: {
    'CNB API key': 'Khóa API CNB',
    'CNB token': 'Token CNB',
    'Generate registration token': 'Tạo token đăng ký',
    'Invalid organization name': 'Tên tổ chức không hợp lệ',
    'Invalid repository': 'Kho lưu trữ không hợp lệ',
    'Leave the CNB API key empty to keep the saved value':
      'Để trống khóa API CNB để giữ nguyên giá trị đã lưu',
    Organization: 'Tổ chức',
    'Organization name is required': 'Tên tổ chức là bắt buộc',
    'CNB organizations always connect with an API Key':
      'Tổ chức CNB luôn kết nối bằng API Key',
    'Optional: the workspace enrols itself at POST /api/account/cnb/register with the X-Reg-Token header.':
      'Tùy chọn: workspace tự đăng ký tại POST /api/account/cnb/register với header X-Reg-Token.',
  },
}

for (const [locale, translations] of Object.entries(cnbCreateTranslations)) {
  Object.assign(newKeys[locale], translations)
}

const clusterProxyTranslations = {
  en: {
    'Cluster engine': 'Cluster engine',
    'Deploy the managed engine to every instance.':
      'Deploy the managed engine to every instance.',
    'Run the managed engine on this instance':
      'Run the managed engine on this instance',
    'Engine is not deployed on the cluster':
      'Engine is not deployed on the cluster',
    'Disable cluster engine': 'Disable cluster engine',
    'Enable cluster engine': 'Enable cluster engine',
    'Failed to load cluster': 'Failed to load cluster',
    'Failed to deploy the engine': 'Failed to deploy the engine',
    'No instances reported yet.': 'No instances reported yet.',
    Applied: 'Applied',
    'Domain is required': 'Domain is required',
    'Invalid domain': 'Invalid domain',
    'Enter a domain without a protocol or path':
      'Enter a domain without a protocol or path',
    'Edit domain {{name}}': 'Edit domain {{name}}',
    'Save domain': 'Save domain',
    'Domain saved': 'Domain saved',
    'Failed to save the domain': 'Failed to save the domain',
    'Test failed: {{reason}}': 'Test failed: {{reason}}',
  },
  zh: {
    'Cluster engine': '集群引擎',
    'Deploy the managed engine to every instance.':
      '将托管引擎部署到所有实例。',
    'Run the managed engine on this instance': '在本实例运行托管引擎',
    'Engine is not deployed on the cluster': '集群尚未部署托管引擎',
    'Disable cluster engine': '停用集群引擎',
    'Enable cluster engine': '启用集群引擎',
    'Failed to load cluster': '集群加载失败',
    'Failed to deploy the engine': '引擎部署失败',
    'No instances reported yet.': '暂无实例上报。',
    Applied: '已应用',
    'Domain is required': '请填写域名',
    'Invalid domain': '域名无效',
    'Enter a domain without a protocol or path': '请输入域名，不要带协议或路径',
    'Edit domain {{name}}': '编辑域名 {{name}}',
    'Save domain': '保存域名',
    'Domain saved': '域名已保存',
    'Failed to save the domain': '保存域名失败',
    'Test failed: {{reason}}': '测试失败：{{reason}}',
  },
  'zh-TW': {
    'Cluster engine': '叢集引擎',
    'Deploy the managed engine to every instance.':
      '將託管引擎部署到所有執行個體。',
    'Run the managed engine on this instance': '在本執行個體執行託管引擎',
    'Engine is not deployed on the cluster': '叢集尚未部署託管引擎',
    'Disable cluster engine': '停用叢集引擎',
    'Enable cluster engine': '啟用叢集引擎',
    'Failed to load cluster': '叢集載入失敗',
    'Failed to deploy the engine': '引擎部署失敗',
    'No instances reported yet.': '尚無執行個體回報。',
    Applied: '已套用',
    'Domain is required': '請填寫網域',
    'Invalid domain': '網域無效',
    'Enter a domain without a protocol or path': '請輸入網域，不要帶協定或路徑',
    'Edit domain {{name}}': '編輯網域 {{name}}',
    'Save domain': '儲存網域',
    'Domain saved': '網域已儲存',
    'Failed to save the domain': '儲存網域失敗',
    'Test failed: {{reason}}': '測試失敗：{{reason}}',
  },
  fr: {
    'Cluster engine': 'Moteur du cluster',
    'Deploy the managed engine to every instance.':
      'Déployez le moteur géré sur chaque instance.',
    'Run the managed engine on this instance':
      'Exécuter le moteur géré sur cette instance',
    'Engine is not deployed on the cluster':
      'Le moteur n’est pas déployé sur le cluster',
    'Disable cluster engine': 'Désactiver le moteur du cluster',
    'Enable cluster engine': 'Activer le moteur du cluster',
    'Failed to load cluster': 'Échec du chargement du cluster',
    'Failed to deploy the engine': 'Échec du déploiement du moteur',
    'No instances reported yet.': 'Aucune instance ne s’est encore signalée.',
    Applied: 'Appliqué',
    'Domain is required': 'Le domaine est obligatoire',
    'Invalid domain': 'Domaine invalide',
    'Enter a domain without a protocol or path':
      'Saisissez un domaine sans protocole ni chemin',
    'Edit domain {{name}}': 'Modifier le domaine de {{name}}',
    'Save domain': 'Enregistrer le domaine',
    'Domain saved': 'Domaine enregistré',
    'Failed to save the domain': 'Échec de l’enregistrement du domaine',
    'Test failed: {{reason}}': 'Échec du test : {{reason}}',
  },
  ja: {
    'Cluster engine': 'クラスターエンジン',
    'Deploy the managed engine to every instance.':
      '管理対象エンジンをすべてのインスタンスにデプロイします。',
    'Run the managed engine on this instance':
      'このインスタンスで管理対象エンジンを実行する',
    'Engine is not deployed on the cluster':
      'クラスターにエンジンがデプロイされていません',
    'Disable cluster engine': 'クラスターエンジンを無効化',
    'Enable cluster engine': 'クラスターエンジンを有効化',
    'Failed to load cluster': 'クラスターの読み込みに失敗しました',
    'Failed to deploy the engine': 'エンジンのデプロイに失敗しました',
    'No instances reported yet.': '報告されたインスタンスはまだありません。',
    Applied: '適用済み',
    'Domain is required': 'ドメインは必須です',
    'Invalid domain': 'ドメインが無効です',
    'Enter a domain without a protocol or path':
      'プロトコルやパスを除いたドメインを入力してください',
    'Edit domain {{name}}': '{{name}} のドメインを編集',
    'Save domain': 'ドメインを保存',
    'Domain saved': 'ドメインを保存しました',
    'Failed to save the domain': 'ドメインの保存に失敗しました',
    'Test failed: {{reason}}': 'テスト失敗：{{reason}}',
  },
  ru: {
    'Cluster engine': 'Движок кластера',
    'Deploy the managed engine to every instance.':
      'Развернуть управляемый движок на всех экземплярах.',
    'Run the managed engine on this instance':
      'Запустить управляемый движок на этом экземпляре',
    'Engine is not deployed on the cluster': 'Движок не развёрнут в кластере',
    'Disable cluster engine': 'Отключить движок кластера',
    'Enable cluster engine': 'Включить движок кластера',
    'Failed to load cluster': 'Не удалось загрузить кластер',
    'Failed to deploy the engine': 'Не удалось развернуть движок',
    'No instances reported yet.': 'Пока нет экземпляров с отчётом.',
    Applied: 'Применено',
    'Domain is required': 'Укажите домен',
    'Invalid domain': 'Недопустимый домен',
    'Enter a domain without a protocol or path':
      'Введите домен без протокола и пути',
    'Edit domain {{name}}': 'Изменить домен {{name}}',
    'Save domain': 'Сохранить домен',
    'Domain saved': 'Домен сохранён',
    'Failed to save the domain': 'Не удалось сохранить домен',
    'Test failed: {{reason}}': 'Проверка не пройдена: {{reason}}',
  },
  vi: {
    'Cluster engine': 'Động cơ cụm',
    'Deploy the managed engine to every instance.':
      'Triển khai động cơ được quản lý tới mọi phiên bản.',
    'Run the managed engine on this instance':
      'Chạy động cơ được quản lý trên phiên bản này',
    'Engine is not deployed on the cluster':
      'Động cơ chưa được triển khai trên cụm',
    'Disable cluster engine': 'Tắt động cơ cụm',
    'Enable cluster engine': 'Bật động cơ cụm',
    'Failed to load cluster': 'Không thể tải cụm',
    'Failed to deploy the engine': 'Không thể triển khai động cơ',
    'No instances reported yet.': 'Chưa có phiên bản nào báo cáo.',
    Applied: 'Đã áp dụng',
    'Domain is required': 'Bắt buộc nhập tên miền',
    'Invalid domain': 'Tên miền không hợp lệ',
    'Enter a domain without a protocol or path':
      'Nhập tên miền không kèm giao thức hoặc đường dẫn',
    'Edit domain {{name}}': 'Sửa tên miền {{name}}',
    'Save domain': 'Lưu tên miền',
    'Domain saved': 'Đã lưu tên miền',
    'Failed to save the domain': 'Không thể lưu tên miền',
    'Test failed: {{reason}}': 'Kiểm tra thất bại: {{reason}}',
  },
}

for (const [locale, translations] of Object.entries(clusterProxyTranslations)) {
  Object.assign(newKeys[locale], translations)
}

async function main() {
  let totalAdded = 0
  let translationsToApply = newKeys
  if (rawLogCapacityOnly) translationsToApply = rawLogCapacityTranslations
  if (process.env.CHANNEL_HIDDEN_ONLY === '1') {
    translationsToApply = channelHiddenTranslations
  }
  if (keyManagerR35Only) translationsToApply = keyManagerR35Translations
  if (process.env.CHANNEL_429_AVOID_ONLY === '1') {
    translationsToApply = channel429AvoidTranslations
  }
  if (process.env.MODEL_KEY_GLOBAL_ONLY === '1') {
    translationsToApply = modelKeyGlobalApplyTranslations
  }
  if (process.env.OVERVIEW_SUMMARY_ONLY === '1') {
    translationsToApply = overviewSummaryTranslations
  }
  if (process.env.CLUSTER_PROXY_ONLY === '1') {
    translationsToApply = clusterProxyTranslations
  }
  if (process.env.CNB_CREATE_ONLY === '1') {
    translationsToApply = cnbCreateTranslations
  }

  for (const [locale, trans] of Object.entries(translationsToApply)) {
    const filePath = path.join(LOCALES_DIR, `${locale}.json`)
    const json = JSON.parse(await fs.readFile(filePath, 'utf8'))

    let count = 0
    for (const key of rawLogCapacityOnly ||
    process.env.CHANNEL_HIDDEN_ONLY === '1' ||
    process.env.CHANNEL_429_AVOID_ONLY === '1' ||
    process.env.OVERVIEW_SUMMARY_ONLY === '1' ||
    process.env.CLUSTER_PROXY_ONLY === '1' ||
    process.env.MODEL_KEY_GLOBAL_ONLY === '1' ||
    process.env.CNB_CREATE_ONLY === '1' ||
    keyManagerR35Only
      ? []
      : retiredWordingKeys) {
      if (Object.prototype.hasOwnProperty.call(json.translation, key)) {
        delete json.translation[key]
        count++
      }
    }

    for (const [key, value] of Object.entries(trans)) {
      if (!Object.prototype.hasOwnProperty.call(json.translation, key)) {
        json.translation[key] = value
        count++
      } else if (json.translation[key] !== value) {
        json.translation[key] = value
        count++
      }
    }

    if (count > 0) {
      json.translation = Object.fromEntries(
        Object.entries(json.translation).sort(([a], [b]) => a.localeCompare(b))
      )
      await fs.writeFile(filePath, stableStringify(json), 'utf8')
    }

    console.log(`${locale}: ${count} translations applied`)
    totalAdded += count
  }

  console.log(`\nTotal: ${totalAdded} translations applied`)
}

main().catch((err) => {
  console.error(err)
  process.exitCode = 1
})
