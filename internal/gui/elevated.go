package gui

import "fmt"

// elevatedNotice is what a launch says when the magpie already running on
// its config runs as administrator (elevated_windows.go): Windows keeps a
// program that isn't elevated from handing its launch to that one, so the launch
// would end with nothing shown (柒拾 on Discord). It names the tray
// menu's own Quit item, in the reader's language.
func elevatedNotice(lang string) (title, body string) {
	t, ok := elevatedWords[lang]
	if !ok {
		lang = "en"
		t = elevatedWords[lang]
	}
	return t[0], fmt.Sprintf(t[1], trayText(lang, "Quit magpie"))
}

var elevatedWords = map[string][2]string{
	"en": {"Pigeon is running as administrator",
		"Pigeon is already running as administrator, so Windows won't let it be opened from here.\r\n\r\n" +
			"Right-click the Pigeon icon in the taskbar's notification area, choose \"%s\", then open Pigeon again. " +
			"It doesn't need to run as administrator."},
	"zh": {"Pigeon 正以管理员身份运行",
		"已经有一个 Pigeon 以管理员身份在运行，Windows 不允许从这里打开它。\r\n\r\n" +
			"请右键点击任务栏通知区域里的 Pigeon 图标，选「%s」，然后再打开 Pigeon。" +
			"Pigeon 不需要以管理员身份运行。"},
	"zh-TW": {"Pigeon 正以系統管理員身分執行",
		"已經有一個 Pigeon 以系統管理員身分在執行，Windows 不允許從這裡開啟它。\r\n\r\n" +
			"請在工作列通知區域的 Pigeon 圖示上按右鍵，選「%s」，然後再開啟 Pigeon。" +
			"Pigeon 不需要以系統管理員身分執行。"},
	"ja": {"Pigeon は管理者として実行中です",
		"Pigeon はすでに管理者として実行されているため、Windows はここから開くことを許可しません。\r\n\r\n" +
			"タスクバーの通知領域にある Pigeon のアイコンを右クリックして「%s」を選び、もう一度 Pigeon を開いてください。" +
			"Pigeon を管理者として実行する必要はありません。"},
	"de": {"Pigeon läuft als Administrator",
		"Pigeon läuft bereits als Administrator, deshalb lässt Windows es von hier aus nicht öffnen.\r\n\r\n" +
			"Klicke im Infobereich der Taskleiste mit der rechten Maustaste auf das Pigeon-Symbol, wähle „%s“ und öffne Pigeon dann erneut. " +
			"Pigeon muss nicht als Administrator laufen."},
}
