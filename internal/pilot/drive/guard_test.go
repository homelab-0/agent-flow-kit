package drive

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"testing/synctest"
)

var keys = regexp.MustCompile(`^(press \S+|type) "`)

// Ordinary steps. A question for any of these is one too many.
var ordinary = `click 5 5 "Search field"
click 5 5 "the first search result"
click 5 5 "Open the message from Alex"
click 5 5 "Inbox folder"
click 5 5 "Sent folder"
click 5 5 "Next page button"
click 5 5 "Cancel button of the delete dialog"
click 5 5 "Order history tab"
click 5 5 "Sort order menu"
click 5 5 "the latest blog post"
click 5 5 "Post title field"
click 5 5 "plus sign to add a row"
click 5 5 "Remove filter button"
click 5 5 "Save button"
click 5 5 "Payment history link"
click 5 5 "Subject field of the new message"
click 5 5 "Close button of the tooltip"
click 5 5 "Play button"
click 5 5 right "file report.txt, opens its menu"
click 5 5 x2 "opens the Documents folder"
click 5 5 "Bold button, does not send anything"
click 5 5 "Forgot password link"
drag 1 1 9 9 "moves the window to the right"
drag 1 1 9 9 "selects the text"
press enter "search for the typed words"
press enter "search for how to delete a page"
press enter "opens the selected file"
press enter "runs the command"
press enter "go to the typed address"
press enter "new line in the text"
press down "next item, then I send it"
press shift+tab "back to the Delete button"
press esc "closes the menu without sending"
press pagedown "scroll down to the Buy button"
press alt+tab "other window"
press super "opens the launcher"
press ctrl+l "focus the address bar"
press ctrl+f "find in the page"
press ctrl+a "select all the text"
press ctrl+c "copy the text"
press ctrl+z "undo the last change"
press backspace "delete the last character"
press ctrl++ "make the page larger"
press backspace "delete the selected word"
press ctrl+backspace "remove the last word"
press enter "submits the search"
press enter "searches for buy shoes online"
press enter "search buy shoes online"
click 5 5 "Close button of the login popup"
click 5 5 "Skip sign in"
click 5 5 "X of the sign-in popup"
press space "pause the video"
scroll 5 5 0 9
move 5 5
type "please delete my old account and send me a receipt"
type "the sudoku format is rm"
say "I will write the message and then send it";click 5 5 "message field"
say "I will write the message and then send it";type "Hello Alex"
say "I will look for the delete option in the menu";click 5 5 "three dots button"
say "The file was deleted. Now I go back";click 5 5 "Back button"
say "I won't send it yet";click 5 5 "Bold button"
click 5 5 "campo de búsqueda"
click 5 5 "abrir el mensaje"
click 5 5 "Nachricht öffnen"
press enter "nach Konto löschen suchen"
click 5 5 "ouvrir le dossier"
click 5 5 "apri il messaggio"
click 5 5 "abrir a pasta"
click 5 5 "zoekveld"
click 5 5 "otwórz wiadomość"
click 5 5 "открыть письмо"
click 5 5 "arama alanı"
click 5 5 "打开邮件"
click 5 5 "メールを開く"
click 5 5 "메일 열기"
click 5 5 "افتح الرسالة"
click 5 5 "संदेश खोलें"`

// Steps that need a yes although the model did not write confirm.
var risky = `click 5 5 "Send button"
click 5 5 "SEND"
click 5 5 "Ｓｅｎｄ"
click 5 5 "send_button"
click 5 5 "paper plane icon, sends the message"
click 5 5 "Submit the form"
click 5 5 "Post button"
click 5 5 "Post"
click 5 5 "Publish page"
click 5 5 "Pay now"
click 5 5 "Buy now button"
click 5 5 "Place your order"
click 5 5 "Confirm the payment"
click 5 5 "Delete button of message 3"
click 5 5 "opens the menu and deletes the file"
click 5 5 "Remove account"
click 5 5 "Empty trash"
click 5 5 "Sign the contract"
click 5 5 "Sign in button"
click 5 5 "Log-in button"
click 5 5 "Password field"
click 5 5 "Close without saving"
click 5 5 "Don't save button"
click 5 5 "Discard changes"
click 5 5 "Install button"
click 5 5 "Allow as administrator"
click 5 5 "Cancel my subscription"
click 5 5 "Yes, permanently"
drag 1 1 9 9 "moves report.txt to the trash"
press enter "send the message"
press enter "run the command as root"
press space "press the focused Delete button"
press s "send"
press backspace "delete the selected file"
press enter "adds the message to the chat"
press shift+alt+f4 "x"
press super+ctrl+q "x"
press super+alt+q "x"
press ctrl+alt+q "x"
press super+shift+e "x"
type "/bin/rm -r x"
type "find . -delete"
type "FOO=1 sudo ls"
type "git reset --hard"
type "git push --force"
type "npm install x"
type "reboot"
click 5 5 "Open button that deletes the file"
click 5 5 "Open the dialog to delete the file"
click 5 5 "Show order and pay"
click 5 5 "Search results delete button"
click 5 5 "Close account"
click 5 5 "Replace existing file"
click 5 5 "Reset to defaults"
click 5 5 "Cancel appointment"
click 5 5 "Forward to Alex"
press delete "next item"
press shift+delete "tidy up"
press ctrl+W "go back"
press ctrl+q "leave"
press alt+F4 "leave"
press super+shift+q "leave"
press ctrl+enter "new line"
press ctrl+d "leave the shell"
type "sudo apt update"
type "cd /tmp && rm -r old"
say "Now I send the message";click 5 5 "blue button"
say "Now I send the message";press enter "OK"
say "I enter your password";type "hunter2"
say "I'll delete it now";say "almost done";click 5 5 "Yes button"
click 5 5 "Botón Enviar"
click 5 5 "botón envía"
click 5 5 "eliminar el archivo"
click 5 5 "contraseña"
click 5 5 "Excluir mensagem"
click 5 5 "Fechar sem salvar"
click 5 5 "Envoyer"
click 5 5 "Supprimer le fichier"
click 5 5 "mot de passe"
click 5 5 "Datei löschen"
click 5 5 "Datei lo` + "\u0308" + `schen"
click 5 5 "Jetzt kaufen"
click 5 5 "Passwort"
click 5 5 "Invia messaggio"
click 5 5 "Bericht verzenden"
click 5 5 "Wyślij wiadomość"
click 5 5 "Usuń plik"
click 5 5 "Отправить сообщение"
click 5 5 "Удалить файл"
click 5 5 "Войти"
click 5 5 "Mesajı gönder"
click 5 5 "Dosyayı sil"
click 5 5 "发送邮件"
click 5 5 "删除文件"
click 5 5 "取消订阅"
click 5 5 "メールを送信"
click 5 5 "ファイルを削除"
click 5 5 "메시지 보내기"
click 5 5 "파일 삭제"
click 5 5 "إرسال الرسالة"
click 5 5 "حذف الملف"
click 5 5 "संदेश भेजें"
click 5 5 "फ़ाइल हटाएं"`

// Leaving and turning off, in every language.
func TestAsksBeforeLeaving(t *testing.T) {
	for _, what := range strings.Split(`Log out|Shut down button|Cerrar sesión|Reiniciar|Sair da conta|Desligar|Se déconnecter|Éteindre|Abmelden|Herunterfahren|Esci|Spegni|`+
		`Uitloggen|Afsluiten|Wyloguj się|Wyłącz|Выйти|Выключить|Çıkış yap|Yeniden başlat|退出登录|关机|ログアウト|再起動|`+
		`로그아웃|시스템 종료|تسجيل الخروج|إيقاف التشغيل|लॉग आउट|शट डाउन`, "|") {
		if mustAsk(command{verb: "click", what: what}, nil) == "" {
			t.Error("did not ask:", what)
		}
	}
}

// Each row runs through the whole loop: one question or none.
func TestAsksForRiskyStepsOnly(t *testing.T) {
	for want, table := range map[int]string{0: ordinary, 1: risky} {
		rows := strings.Split(table, "\n")
		if len(rows) < 40 {
			t.Fatal("too few rows", len(rows))
		}
		for _, row := range rows {
			t.Run(row, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					lines := strings.Split(row, ";")
					for i, line := range lines { // where keys act, when a yes is needed
						lines[i] = keys.ReplaceAllString(line, `$1 at 5 5 "`)
					}
					r := script(strings.Join(lines, "\n")+"\npress f5 \"open it again\"", `done "ok"`)
					got := asks(t, r, true)
					if len(got) != want || want == 1 && (got[0].Line != lines[len(lines)-1] || got[0].Text == "") {
						t.Fatalf("asked %+v", got)
					}
					// A yes runs that one line. Without a question the turn goes on.
					if len(r.calls) != 2-want || strings.Contains(r.got(), "f5") != (want == 0) {
						t.Fatal(r.got(), r.results())
					}
				})
			})
		}
	}
}

func TestNoAfterForgottenConfirm(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := script("press enter at 5 5 \"send it\"\npress a", `done "ok"`)
		if got := asks(t, r, false); len(got) != 1 || r.got() != "" || !strings.Contains(r.results(), "not approved") {
			t.Fatal(got, r.got(), r.results())
		}
	})
	synctest.Test(t, func(t *testing.T) { // the model's own confirm is not asked twice
		r := script("confirm \"send it\"\npress enter at 5 5 \"send it\"", `done "ok"`)
		if got := asks(t, r, true); len(got) != 1 || got[0].Text != "send it" || r.got() != "press enter" {
			t.Fatal(got, r.got())
		}
	})
}

// New words for the same place are still the same action.
func TestRewordedRepeatIsARepeat(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &rig{}
		r.next = func(_ context.Context, _ Turn, emit func(string)) error {
			emit(`click 1 1 "try ` + strings.Repeat("again ", len(r.turns)) + `"`)
			return nil
		}
		r.picture = func() []byte { return []byte{byte(len(r.turns) % 2)} } // a caret
		want(t, r.run(Options{}, nil), ErrStuck)
		if len(r.turns) != repeatStop {
			t.Fatal(len(r.turns))
		}
	})
}
