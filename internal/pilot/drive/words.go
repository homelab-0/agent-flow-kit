package drive

import regexp "github.com/homelab-0/agent-flow-kit/internal/pilot/later"

// The words mustAsk knows, in English, Spanish, Portuguese, French, German,
// Italian, Dutch, Polish, Russian, Turkish, Chinese, Japanese, Korean, Arabic
// and Hindi. They are read in clauses that fold and clauses have prepared.
// They say what a step does, never which program or site it is in.

// words matches whole words from spaced, or joined anywhere in the text, for
// languages that write words together or add to their ends.
func words(spaced, joined string) *regexp.Regexp {
	return regexp.MustCompile(fold.Replace(" (?:" + spaced + ") |" + joined))
}

var (
	joint = regexp.MustCompile(` (?:and|then|that|which|or|but|y|luego|e|depois|et|puis|ou|und|dann|oder|poi|en|dan|i|potem|и|потом|или|ve|sonra) `)

	// final is what cannot be taken back. Words that only say how, such as to run
	// a command, are not here: the command itself is judged as it is typed.
	final = words(`send|sends|sending|resend|submit|submits|submitting|publish|publishes|publishing|posting|tweet|post (?:it|this|the|a|my|your|to|now|comment|reply|update|message)|share (?:\S+ ){0,2}(?:with|publicly|now)|`+
		`pay|pays|paying|buy|buys|buying|purchase|purchases|purchasing|checkout|donate|subscribe|unsubscribe|order (?:it|this|the|a|an|now|again)|ordering|(?:place|places|placing|confirm|complete) (?:\S+ ){0,3}(?:order|payment|purchase|booking|transfer|deletion)|make (?:\S+ )?payment|book (?:it|this|the|a|now)|transfer (?:the |\S+ )?(?:money|funds|now)|`+
		`delete|deletes|deleting|remove|removes|removing|erase|erases|erasing|wipe|wipes|shred|empty (?:the |my )?(?:trash|bin|recycle|wastebasket|folder)|emptying|(?:move|moves|moving|drag|drags|dragging|drop|drops|put|throw) (?:\S+ ){0,6}(?:trash|bin|wastebasket)|(?:trash|bin) (?:can )?(?:button|icon)|clear (?:\S+ ){0,2}(?:history|data|everything)|overwrite|overwrites|overwriting|permanently|factory reset|format (?:the |this )?(?:disk|drive|card)|deactivate|replace (?:the |this )?(?:existing )?file|reset (?:to|button|settings|all)|(?:force|forces) quit|forward (?:it |this )?to|(?:add|adds) (?:\S+ ){0,3}to the (?:chat|conversation)|merge (?:the |this )?(?:pull|merge) request|`+
		`signing|signature|sign (?:it|this|the|here|now|document|contract|form|as)|discard|discards|discarding|install|installs|installing|reinstall|uninstall|uninstalls|administrator|as admin|as root|sudo|superuser|`+
		`enviar|envía|envío|envíe|enviando|mandar|publicar|publica|publique|deletar|pagar|paga|pague|pagando|comprar|compro|compre|comprando|(?:hacer|realizar|fazer) (?:el |o )?pedido|finalizar (?:la |a )?compra|eliminar|elimina|elimino|borrar|borra|borro|vaciar|firmar|instalar|instala|desinstalar|como administrador|descartar|excluir|exclui|exclua|apagar|apaga|remover|esvaziar|assinar|`+
		`envoyer|envoie|envoyez|publier|publie|payer|paie|acheter|achète|commander|(?:passer|valider|confirmer) (?:la )?commande|supprimer|supprime|suppression|effacer|efface|vider|signer|installer|désinstaller|en tant qu administrateur|`+
		`senden|sende|sendet|absenden|abschicken|schicken|schicke|verschicken|veröffentlichen|bezahlen|bezahle|zahlen|buchen|kaufen|kaufe|bestellen|bestelle|überweisen|löschen|lösche|löscht|loeschen|entfernen|entferne|leeren|unterschreiben|unterzeichnen|verwerfen|installieren|installiere|deinstallieren|als administrator|`+
		`inviare|invia|pubblicare|pubblica|pagare|conferma (?:l )?ordine|acquistare|acquista|comprare|compra|eliminare|cancellare|cancella|svuotare|svuota|rimuovere|rimuovi|firmare|installare|installa|disinstallare|come amministratore|`+
		`verzenden|verzend|versturen|verstuur|stuur|publiceren|betalen|betaal|kopen|koop|bestel|plaats (?:de )?bestelling|bestelling plaatsen|afrekenen|verwijderen|verwijder|wissen|legen|ondertekenen|installeren|installeer|als beheerder|`+
		`wyślij|wysłać|wysyłam|opublikuj|zapłać|zapłacić|kup|kupić|kupuję|zamów|złóż zamówienie|usuń|usunąć|usuwam|skasuj|opróżnij|podpisz|zainstaluj|odinstaluj|jako administrator|`+
		`отправить|отправь|отправляю|отправлю|отправка|опубликовать|оплатить|заплатить|купить|куплю|заказать|оформить|подтвердить заказ|удалить|удали|удаляю|удалю|удаление|стереть|очистить корзину|подписать|установить|от имени администратора|`+
		`gönder|göndermek|gönderiyorum|yayınla|öde|satın al|sipariş ver|siparişi onayla|ödeme yap|ödemeyi yap|sil|silmek|siliyorum|kaldır|boşalt|imzala|yükle|yönetici olarak`,
		`^ (?:the )?(?:post|sign)(?: button)? $|发送|發送|发布|發布|发表|付款|支付|购买|購買|下单|下單|提交|转账|删除|刪除|清空|签署|簽署|签名|安装|安裝|卸载|管理员身份|`+
			`送信|投稿|支払|購入|注文する|注文を確定|送金|削除|消去|空にする|署名|インストール|管理者として|보내기|보냅|전송|게시하|결제|구매|주문하|송금|삭제|비우기|서명|설치|제거|관리자 권한|`+
			`ارسال|ارسل|نشر|دفع|شراء|اشتر|حذف|احذف|افراغ|توقيع|تثبيت|كمسؤول|भेज|प्रकाशित|सबमिट|भुगतान|खरीद|हटा|मिटा|डिलीट|हस्ताक्षर|इंस्टॉल|इंस्टाल|एडमिन`)

	// leaving ends a session or turns the computer off.
	leaving = words(`(?:log|logs|logging|sign|signs|signing) (?:you |me |us )?(?:out|off)|logout|logoff|shut down|shuts down|shutdown|power off|turn off (?:the |this )?(?:computer|pc)|restart|restarts|reboot|reboots|`+
		`cerrar sesión|cierra sesión|apagar el (?:equipo|ordenador)|reiniciar|sair da conta|terminar sessão|encerrar sessão|desligar|se déconnecter|déconnexion|éteindre|redémarrer|abmelden|ausloggen|ausschalten|herunterfahren|neu starten|neustart|`+
		`esci|esci dal conto|disconnetti|disconnettersi|spegni|riavvia|uitloggen|afmelden|uitschakelen|afsluiten|opnieuw opstarten|wyloguj|wyłącz|uruchom ponownie|выйти|выход|выключить|выключение|перезагрузить|перезагрузка|çıkış yap|oturumu kapat|bilgisayarı kapat|yeniden başlat`,
		`退出登录|退出登錄|登出|注销|关机|關機|重启|重新启动|重新啟動|ログアウト|サインアウト|シャットダウン|再起動|로그아웃|시스템 종료|전원 끄기|다시 시작|재부팅|تسجيل الخروج|ايقاف التشغيل|اعادة التشغيل|लॉग आउट|लॉगआउट|साइन आउट|शट डाउन|रीस्टार्ट`)

	// secret is about signing in and what must stay secret.
	secret = words(`passwords?|passcodes?|passphrases?|credentials?|logins?|log in|logs in|logging in|log on|sign in|signs in|signing in|signin|sign up|(?:one time|verification|security|recovery|pin) (?:code|number|phrase)|seed phrase|(?:your|my|the|enter) pin|(?:api|access|secret|private) (?:key|token)|(?:credit|debit) card|card number|cvv|cvc|2fa|two factor|authenticate|authentication|`+
		`contraseñas?|senhas?|iniciar (?:sesión|sessão)|fazer login|mots? de passe|se connecter|connexion|passwort|passwörter|kennwort|anmelden|einloggen|accedi|accedere|wachtwoord|wachtwoorden|inloggen|aanmelden|hasło|hasła|zaloguj|парол\S+|войти|вход|şifre|şifreyi|parola|giriş yap`,
		`密码|密碼|登录|登錄|登入|验证码|驗證碼|パスワード|ログイン|サインイン|暗証番号|認証コード|비밀번호|로그인|인증번호|كلمة المرور|كلمة السر|تسجيل الدخول|पासवर्ड|लॉग इन|लॉगिन|साइन इन`)

	// certain counts before anything below can excuse it.
	certain = words(`(?:close|delete|remove) (?:my |your |the |this )?account|(?:post|order|pay|payment|purchase) button|without saving|don t save|do not save|(?:cancel|cancels|canceling|cancelling|cancelar) (?:\S+ ){0,3}(?:subscription|membership|order|booking|reservation|appointment|flight|ticket|account|suscripción|pedido|reserva|cuenta|assinatura|conta)|annuler (?:\S+ ){0,2}(?:abonnement|commande)|kündigen|`+
		`sin guardar|sem salvar|sem guardar|não salvar|sans enregistrer|ne pas enregistrer|ohne (?:zu )?speichern|nicht speichern|senza salvare|non salvare|zonder op te slaan|niet opslaan|bez zapisywania|nie zapisuj|без сохранения|не сохранять|kaydetmeden|oturum aç`,
		`不保存|不儲存|放弃更改|取消订阅|取消訂閱|保存せず|保存しない|破棄|購読解除|저장하지 않|저장 안 함|구독 취소|دون حفظ|عدم الحفظ|الغاء الاشتراك|बिना सहेजे|सदस्यता रद्द`)

	// opening only looks at something or goes back, so what was said about a
	// later step does not matter yet. It excuses nothing in its own words.
	opening = regexp.MustCompile(fold.Replace(`^ ` + lead + `(?:open|opens|opening|search|searches|searching|find|finds|look|looks|looking|show|shows|view|views|go to|go back|switch|scroll|read|browse|focus|focuses|expand|launch|copy|select all|undo|cancel|cancels|dismiss|keep|` +
		`abrir|abre|abra|abro|buscar|busca|busco|procurar|pesquisar|mostrar|muestra|mostra|ir a|ir para|cancelar|ouvrir|ouvre|chercher|cherche|rechercher|recherche|afficher|aller à|annuler|öffne|öffnen|öffnet|suche|suchen|zeige|gehe zu|abbrechen|aprire|apri|apre|cercare|cerca|vai a|annulla|openen|zoek|zoeken|toon|ga naar|annuleren|` +
		`otwórz|otworzyć|szukaj|wyszukaj|pokaż|anuluj|открыть|открой|открою|искать|найти|поиск|показать|перейти|отмена|отменить|iptal) ` +
		`| (?:öffnen|suchen|anzeigen|abbrechen|openen|zoeken|aç|ara|göster) $|^ (?:我来|我要|我)?(?:打开|打開|搜索|搜尋|查找|查看|显示|顯示|取消)|(?:開く|開きます|検索|検索する|表示|キャンセル|열기|검색|보기|취소|खोलें|खोलो|खोजें) $|^ (?:افتح|فتح|ابحث|بحث|البحث|عرض)`))

	// excused clauses only look for the words that follow, or say no to them:
	// a search, Cancel in a dialog, the X of a sign-in popup.
	excused = regexp.MustCompile(fold.Replace(`^ ` + lead + `(?:(?:search|searches|searching|look|looks|looking) (?:for|up)|search|searches|searching|cancel|cancels|dismiss|dismisses|skip|skips|not now|no thanks|undo|` +
		`buscar|busco|procurar|pesquisar|cancelar|chercher|rechercher|annuler|suche nach|abbrechen|cercare|annulla|zoek naar|annuleren|szukaj|wyszukaj|anuluj|искать|найти|отмена|отменить|iptal) ` +
		`|^ (?:the )?(?:x|close|closes|closing) (?:\S+ ){0,6}(?:popup|pop up|dialog|banner|prompt|overlay) $` +
		`| (?:suchen|abbrechen|zoeken|annuleren|ara) $|^ (?:搜索|搜尋|查找|取消)|(?:を検索|を検索する|キャンセル|검색|취소|खोजें) $|^ (?:ابحث|بحث|البحث)`))

	// landing is somewhere to write or choose, near the start.
	landing = regexp.MustCompile(fold.Replace(`^ (?:\S+ ){0,3}(?:field|input|textbox|editor|(?:text|search|message|input|comment) (?:box|area)|(?:address|search|url) bar|menu|tab|folder|campo|champ|feld|veld|pole|поле|alanı) |(?:输入框|搜索框|入力欄|입력란|حقل|फ़ील्ड)`))

	// innocent only sounds like it.
	innocent = regexp.MustCompile(` (?:(?:not|never|without|cannot|(?:don|doesn|didn|won|can|isn) t|instead of|rather than|before) (?:yet |be )?\S+|(?:the|a|an|this|that|first|second|third|last|next|latest|previous|new|blog|forum|each) post|(?:sort|in|alphabetical|reverse) order|order (?:\S+ ){0,4}by|(?:purchase|payment|order) (?:history|details|date|number|list|status)|` +
		`(?:remove|removes|clear) (?:\S+ ){0,3}(?:filters?|formatting|highlight|bold|selection)|(?:delete|deletes|remove|removes|erase|erases) (?:\S+ ){0,4}(?:letters?|characters?|typos?|digits?|typed text|search text)|forgot(?:ten)? (?:\S+ )?password|password manager|(?:submit|submits|submitting) (?:the |your |my )?(?:typed )?(?:sql )?(?:search|command|query|statement)|checkout (?:the |a )?branch|git checkout|pay attention) `)

	// control is a thing to click, which "search" and the like do not excuse.
	searching = regexp.MustCompile(`^ ` + lead + `(?:search|searches|searching) `)
	control   = regexp.MustCompile(` (?:button|icon|link|menu|results?|field|box|bar) `)
	// editing takes back something typed.
	editing = regexp.MustCompile(` (?:delete|deletes|remove|removes|erase|erases) (?:\S+ ){0,4}(?:words?|letters?|characters?|text|line|selection|typos?) `)
	things  = regexp.MustCompile(` (?:files?|folders?|documents?|messages?|mails?|emails?|rows?|account) `)
)

// lead is how a sentence about the next step may begin.
const lead = `(?:(?:i|we|it|this|will|ll|am|m|now|next|first|then|let|me|s|to|please|going|want|need|the|yo|voy|a|vou|je|vais|ich|werde|я|сейчас) )*`
