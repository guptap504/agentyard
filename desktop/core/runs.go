package core

// What a file does when it's opened: whether it would run, and whether it's
// for another app than the editor.

import (
	"io/fs"
	"path/filepath"
	"strings"
)

func set(words string) map[string]bool {
	m := map[string]bool{}
	for w := range strings.FieldsSeq(words) {
		m[w] = true
	}
	return m
}

var (
	// runAnywhere are the kinds of files and bundles that run, install,
	// mount or lead on to something else on one system or another. No system
	// has another use for those of the others, so it's one list.
	runAnywhere = set(`app appex command tool action workflow scpt scptd terminal inetloc fileloc webloc vncloc afploc ftploc
		pkg mpkg dmg sparseimage sparsebundle xip mobileconfig prefpane saver bundle plugin kext osax component xpc wdgt service
		mdimporter qlgenerator colorpicker definition shortcut safariextz safariextension
		com exe scr pif cpl bat cmd ps1 psm1 psd1 ps1xml psc1 cdxml vbs vbe jse wsf wsh wsc sct hta msc msi msp mst msu msix msixbundle appx appxbundle
		appinstaller application gadget lnk url website scf reg inf ins isp job chm hlp diagcab diagpkg xll settingcontent-ms
		library-ms search-ms searchconnector-ms appref-ms theme themepack deskthemepack rdp msrcincident
		iso img vhd vhdx
		desktop appimage run deb rpm snap flatpak flatpakref flatpakrepo
		jar jnlp pyc pyo pyw pyz pyzw`)
	// runOnWindows are scripts that run there when they're opened, where
	// other systems show them in an editor.
	runOnWindows = set(`js mjs py rb pl php tcl sh bash cmdline`)

	// inApps are the kinds that another app shows better than the editor, also
	// where they're text.
	inApps = set(`png jpg jpeg jpe gif webp heic heif avif bmp tif tiff ico icns svg svgz psd ai sketch fig xcf raw
		pdf ps eps epub mobi djvu
		rtf doc docx docm dot dotx odt pages xls xlsx xlsm xlsb ods numbers ppt pptx pptm pps ppsx odp key vsd vsdx ics vcf eml
		html htm xhtml mhtml webarchive
		mp3 m4a wav aiff flac ogg oga opus aac mp4 m4v mov mkv webm avi mpg mpeg 3gp ogv
		zip tar gz tgz bz2 xz zst 7z rar
		ttf otf woff woff2 stl obj glb gltf usdz`)
	// texts are common kinds of text. One of these or of inApps isn't a
	// program though it may have the bit of one, as each file of some disks
	// has.
	texts = set(`txt text md markdown rst adoc log csv tsv json jsonl yaml yml toml ini cfg conf xml css scss less go mod sum rs c h cc cpp hpp m mm swift kt java
		ts tsx jsx vue svelte sql proto lock diff patch tex bib`)
)

// ext is a name's extension as the system takes it: Windows leaves out dots
// and spaces at a name's end.
func ext(name string) string {
	return strings.ToLower(strings.TrimPrefix(filepath.Ext(strings.TrimRight(name, ". ")), "."))
}

// runs says that opening a file of this name would, or could, run something on
// goos. mode is the file's.
func runs(goos, name string, mode fs.FileMode) bool {
	e := ext(name)
	switch {
	case runAnywhere[e], goos == "windows" && runOnWindows[e]:
		return true
	case goos == "windows" && strings.Contains(name, ":"): // another stream of the file
		return true
	}
	return goos != "windows" && mode.IsRegular() && mode&0o111 != 0 && !inApps[e] && !texts[e]
}

// windowsRuns are the extensions that Windows adds by itself to a name without
// one.
var windowsRuns = []string{".com", ".exe", ".bat", ".cmd", ".vbs", ".vbe", ".js", ".jse", ".wsf", ".wsh", ".msc", ".lnk", ".pif", ".ps1"}

// twin says that Windows could take path, which has no extension, for a
// program beside it.
func twin(goos, path string, there func(string) bool) bool {
	if goos != "windows" || ext(path) != "" {
		return false
	}
	for _, e := range windowsRuns {
		if there(path + e) {
			return true
		}
	}
	return false
}
