import QtQuick 2.15
import QtQuick.Controls 2.15

Item {
    id: headingElement

    implicitHeight: headingTopPad + headingItem.contentHeight + headingBottomPad

    property int headingLevel: 1

    // Properties passed from ContentRenderer
    property real scaleFactor: 2
    property int textSize: 18
    property int padding: 30
    property string fontFamily: "Maple Mono"
    property string text: ""
    property int modelIndex: -1

    // ---- heading emoji tinting -------------------------------------------
    // Headings are rendered as rich text when they contain one of the emoji
    // below, wrapping each one in <font color=...>. The device has monochrome
    // emoji glyphs, so they take the text colour; body text stays plain.
    readonly property var emojiColors: ({
        // hearts and fire: red
        "❤️": "#c62828", "❤": "#c62828", "💖": "#c62828", "💗": "#c62828",
        "💓": "#c62828", "💘": "#c62828", "💝": "#c62828", "❣️": "#c62828",
        "🔥": "#c62828", "🌹": "#c62828", "🍎": "#c62828", "🍓": "#c62828",
        "🍒": "#c62828", "🍅": "#c62828", "🌶️": "#c62828",
        // hearts and earth: green
        "💚": "#2e7d32", "🌲": "#2e7d32", "🌳": "#2e7d32", "🌴": "#2e7d32",
        "🌿": "#2e7d32", "🍀": "#2e7d32", "🌱": "#2e7d32", "🌵": "#2e7d32",
        "🍃": "#2e7d32", "🎄": "#2e7d32", "🥦": "#2e7d32", "🥬": "#2e7d32",
        "🍏": "#2e7d32", "🐸": "#2e7d32", "🐢": "#2e7d32", "🌍": "#2e7d32",
        "🌎": "#2e7d32", "🌏": "#2e7d32",
        // blue: tech, water, sky
        "🤖": "#1565c0", "💙": "#1565c0", "💻": "#1565c0", "🖥️": "#1565c0",
        "⌨️": "#1565c0", "📱": "#1565c0", "🛰️": "#1565c0", "🌐": "#1565c0",
        "🌊": "#1565c0", "💧": "#1565c0", "❄️": "#1565c0", "☔": "#1565c0",
        "⛄": "#1565c0", "🐟": "#1565c0", "🐬": "#1565c0", "🐳": "#1565c0",
        "🧊": "#1565c0", "🔵": "#1565c0",
        // purple
        "💜": "#6a1b9a", "🟣": "#6a1b9a", "🔮": "#6a1b9a", "🍇": "#6a1b9a",
        "🍆": "#6a1b9a", "👾": "#6a1b9a",
        // gold: sun, stars, light, smileys
        "☀️": "#b26a00", "☀": "#b26a00", "🌞": "#b26a00", "⭐": "#b26a00",
        "🌟": "#b26a00", "✨": "#b26a00", "⚡": "#b26a00", "💡": "#b26a00",
        "😀": "#b26a00", "😃": "#b26a00", "😄": "#b26a00", "😁": "#b26a00",
        "😊": "#b26a00", "😉": "#b26a00", "🙂": "#b26a00", "😎": "#b26a00",
        "🤔": "#b26a00",
        // orange
        "🧡": "#d84315", "🍊": "#d84315", "🥕": "#d84315", "🎃": "#d84315",
        "🦊": "#d84315", "🟠": "#d84315",
        // brown: books, coffee, animals
        "📚": "#6d4c41", "📖": "#6d4c41", "📜": "#6d4c41", "☕": "#6d4c41",
        "🍩": "#6d4c41", "🍪": "#6d4c41", "🐻": "#6d4c41", "🦉": "#6d4c41",
        "📦": "#6d4c41", "✉️": "#6d4c41",
        // pink
        "🌸": "#c2185b", "🌺": "#c2185b", "🌷": "#c2185b", "💐": "#c2185b",
        "🦩": "#c2185b",
        // grey / silver
        "🌒": "#455a64", "🌓": "#455a64", "🌔": "#455a64", "🪨": "#455a64",
        "⚙️": "#455a64", "🔧": "#455a64", "🔨": "#455a64"
    })

    function escapeHtml(s) {
        return s.replace(/&/g, "&amp;").replace(/</g, "&lt;")
                .replace(/>/g, "&gt;").replace(/"/g, "&quot;")
    }

    function escapeRegExp(s) {
        return s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")
    }

    // Returns { text, rich }: plain text untouched when no mapped emoji is
    // present; otherwise HTML-escaped text with mapped emoji wrapped in
    // colour spans (longest emoji matched first, single pass so nested
    // sequences are not re-wrapped).
    function decorateEmoji(raw) {
        var keys = Object.keys(emojiColors)
        var found = false
        for (var i = 0; i < keys.length; i++) {
            if (raw.indexOf(keys[i]) !== -1) {
                found = true
                break
            }
        }
        if (!found) {
            return {"text": raw, "rich": false}
        }
        keys.sort(function(a, b) { return b.length - a.length })
        var pattern = new RegExp(keys.map(escapeRegExp).join("|"), "g")
        var out = escapeHtml(raw).replace(pattern, function(m) {
            return '<font color="' + emojiColors[m] + '">' + m + '</font>'
        })
        return {"text": out, "rich": true}
    }

    readonly property var decorated: decorateEmoji(text)

    // Vertical margins around a heading, in multiples of the body text size
    // (Lagrange gives headings notably more breathing room than paragraphs).
    function headingTopEm() {
        switch (headingLevel) {
        case 1: return 1.1
        case 2: return 0.8
        default: return 0.6
        }
    }
    function headingBottomEm() {
        switch (headingLevel) {
        case 1: return 0.45
        case 2: return 0.3
        default: return 0.2
        }
    }
    readonly property real headingTopPad: Math.round(headingTopEm() * textSize * scaleFactor)
    readonly property real headingBottomPad: Math.round(headingBottomEm() * textSize * scaleFactor)

    // Signals
    signal clicked(string url)
    signal close()

    function unloading() {
    }

    Text {
        id: headingItem
        anchors.left: parent.left
        anchors.leftMargin: Math.round(padding * scaleFactor)
        anchors.top: parent.top
        anchors.topMargin: headingElement.headingTopPad
        width: parent.width - (Math.round(padding * scaleFactor) * 2)
        text: headingElement.decorated.text
        textFormat: headingElement.decorated.rich ? Text.StyledText : Text.PlainText
        font.family: parent.fontFamily
        font.pixelSize: Math.round((textSize + (4 - headingLevel) * 2) * scaleFactor)
        font.bold: true
        color: "#000000"
        wrapMode: Text.WordWrap

        onTextChanged: {
        }
    }

}
