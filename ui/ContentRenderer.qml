import QtQuick 2.15
import QtQuick.Controls 2.15
import QtQuick.Layouts 1.15

Item {
    id: contentRenderer
    implicitHeight: contentColumn.height

    // Properties
    property string content: ""
    property bool plainText: false  // render lines verbatim, not as gemtext
    property real scaleFactor: 2
    property int textSize: 18
    property int padding: 30  // Default padding
    property string fontFamily: "Maple Mono"

    // Spacing rhythm (in multiples of the body text size), Lagrange-inspired:
    // - lineSpacingEm is the small gap between consecutive lines/blocks that
    //   aren't separated by a blank line (paragraph continuations, link lists).
    // - paraSpacingEm is the amount of vertical space a blank source line adds
    //   (a real paragraph break), minus the two small gaps around it.
    property real lineSpacingEm: 0.06
    property real paraSpacingEm: 0.85

    // Model to hold all content items
    ListModel {
        id: contentModel
    }

    // One shared Component per element type, created lazily on first use.
    // Creating a Component per line (the old way) made long pages slow to open.
    property var componentCache: ({})
    property var componentPaths: ({
        "text": "qrc:/ui/GeminiTextElement.qml",
        "heading": "qrc:/ui/GeminiHeadingElement.qml",
        "link": "qrc:/ui/GeminiLinkElement.qml",
        "preformatted": "qrc:/ui/GeminiPreformattedElement.qml",
        "blockquote": "qrc:/ui/GeminiBlockquoteElement.qml",
        "list": "qrc:/ui/GeminiListElement.qml",
        "image": "qrc:/ui/GeminiImageElement.qml",
        "inlineImage": "qrc:/ui/GeminiInlineImage.qml"
    })

    function componentFor(type) {
        if (componentCache[type] !== undefined) {
            return componentCache[type]
        }
        var path = componentPaths[type]
        var component = path ? Qt.createComponent(path) : null
        componentCache[type] = component
        return component
    }

    // Blank source lines become a simple spacer item (no component creation).
    Component {
        id: spacerComponent
        Item {
        }
    }

    // Column to hold all content elements
    Column {
        id: contentColumn
        width: parent.width
        spacing: Math.round(lineSpacingEm * textSize * scaleFactor)

        // Repeater to render items from the model
        Repeater {
            id: contentRepeater
            model: contentModel

            delegate: Item {
                width: contentColumn.width
                implicitHeight: element ? element.implicitHeight : 0

                // Property to hold the created element
                property var element: null

                // Create the element when delegate is loaded
                Component.onCompleted: {
                    var delegateItem = this
                    // Access model data using model[index] syntax for ListModel
                    var idx = index
                    var modelType = contentModel.get(idx).type
                    var modelText = contentModel.get(idx).text || ""
                    var modelUrl = contentModel.get(idx).url || ""
                    var modelLevel = contentModel.get(idx).level || 1
                    var modelItems = contentModel.get(idx).items || []
                    var modelListType = contentModel.get(idx).listType || "unordered"
                    var modelImagePath = contentModel.get(idx).imagePath || ""
                    var modelMimeType = contentModel.get(idx).mimeType || ""

                    // Blank source lines become paragraph spacing instead of an
                    // empty text row: reserve paraSpacingEm (minus the two small
                    // Column gaps that will flank it).
                    if (modelType === 'text' && modelText === '') {
                        var blankLinePx = Math.max(1, Math.round((paraSpacingEm - 2 * lineSpacingEm) * textSize * scaleFactor))
                        element = spacerComponent.createObject(delegateItem, {"implicitHeight": blankLinePx})
                        return
                    }

                    var elementComponent = contentRenderer.componentFor(modelType)
                    if (!elementComponent) {
                        return
                    }

                    if (!elementComponent || elementComponent.status !== 1) {
                        return
                    }

                    var props = {
                        "width": contentColumn.width,
                        "scaleFactor": scaleFactor,
                        "textSize": textSize,
                        "padding": padding,
                        "fontFamily": fontFamily
                    }

                    if (modelType === 'text' || modelType === 'heading' || modelType === 'blockquote' || modelType === 'preformatted') {
                        props.text = modelText
                    }
                    if (modelType === 'heading') {
                        props.headingLevel = modelLevel
                    }
                    if (modelType === 'link') {
                        props.url = modelUrl
                        props.text = modelText
                    }
                    if (modelType === 'list') {
                        var parsedItems = modelItems ? JSON.parse(modelItems) : []
                        props.items = parsedItems
                        props.listType = modelListType
                    }
                    if (modelType === 'image') {
                        props.imagePath = modelImagePath
                        props.mimeType = modelMimeType
                    }
                    if (modelType === 'inlineImage') {
                        props.imageUrl = modelImagePath
                        props.mimeType = modelMimeType
                    }

                    element = elementComponent.createObject(delegateItem, props)
                    element.modelIndex = idx

                    if (element) {
                        element.clicked.connect(function(url) { contentRenderer.urlClicked(url, element) })
                    }
                }
            }
        }
    }

    // Signals
    signal urlClicked(string url, var clickedElement)
    signal close()

    function unloading() {
        contentModel.clear()
    }

    // Function to append an inline image to existing content
    // If insertAfterElement is provided, the image is inserted after that element
    // Otherwise, the image is appended to the end
    // imageUrl is the original Gemini URL (used for duplicate detection)
    function appendInlineImage(inlineContent, insertAfterElement, imageUrl) {
        var lines = inlineContent.split('\n')
        var firstLine = lines[0].trim()
        var mimeType = firstLine.substring(7) // Remove 'inline/' (7 chars)
        var imagePath = ""
        if (lines.length > 1) {
            imagePath = lines[1].trim()
        }

        // Check if an inline image with this imageUrl already exists to prevent duplicates
        // Use imageUrl (original URL) instead of imagePath (temp file) for detection
        for (var i = 0; i < contentModel.count; i++) {
            var item = contentModel.get(i)
            if (item && item.type === "inlineImage" && item.imageUrl === imageUrl) {
                return
            }
        }

        // Find the index of the element to insert after
        var insertIndex = contentModel.count
        if (insertAfterElement) {
            // First try to find using model index from element property
            if (insertAfterElement.modelIndex !== undefined && insertAfterElement.modelIndex >= 0) {
                insertIndex = insertAfterElement.modelIndex + 1
            } else {
                // Fallback: search for element in repeater items
                for (var i = 0; i < contentRepeater.items.length; i++) {
                    var item = contentRepeater.items[i]
                    if (item.element === insertAfterElement) {
                        insertIndex = i + 1
                        break
                    }
                }
            }
        }

        // Insert into model at correct position
        contentModel.insert(insertIndex, {
            "type": "inlineImage",
            "imagePath": imagePath,
            "imageUrl": imageUrl,
            "mimeType": mimeType
        })
    }

    // Function to clear all content
    function clearContent() {
        contentModel.clear()
    }

    // Function to parse and display Gemini content (replaces all content)
    function parseAndDisplayGeminiContent(content) {
        clearContent()

        if (!content) {
            content = "No content"
        }

        // Check if this is an image by looking at the first line for MIME type
        var lines = content.split('\n')
        if (lines.length > 0) {
            var firstLine = lines[0].trim()
            if (firstLine.startsWith('inline/image/')) {
                var imagePath = ""
                var mimeType = firstLine.substring(13) // Remove 'inline/image/'
                if (lines.length > 1) {
                    imagePath = lines[1].trim()
                }

                // Note: Duplicate check is only done in appendInlineImage (for clicked links)
                // Here we just add the inline image directly from page content

                contentModel.append({
                    "type": "inlineImage",
                    "imagePath": imagePath,
                    "imageUrl": imagePath,  // Use imagePath as URL for initial content
                    "mimeType": mimeType
                })
                return
            } else if (firstLine.startsWith('image/')) {
                var imagePath = ""
                var mimeType = firstLine
                if (lines.length > 1) {
                    imagePath = lines[1].trim()
                }
                contentModel.append({
                    "type": "image",
                    "imagePath": imagePath,
                    "mimeType": mimeType
                })
                return
            }
        }

        // Parse the content line by line
        var inPreformatted = false
        var preformattedContent = ""
        var listItems = []
        var listType = ""

        for (var i = 0; i < lines.length; i++) {
            var line = lines[i]

            // Handle preformatted text blocks
            if (inPreformatted) {
                if (line.startsWith('`')) {
                    inPreformatted = false
                    contentModel.append({
                        "type": "preformatted",
                        "text": preformattedContent
                    })
                    preformattedContent = ""
                } else {
                    preformattedContent += line + '\n'
                }
                continue
            }

            if (line.startsWith('`')) {
                inPreformatted = true
                continue
            }

            // Handle different line types
            if (line.startsWith('* ') || line.startsWith('- ')) {
                var listItemText = line.substring(2)
                listItems.push(listItemText)
                listType = "unordered"
            } else if (line.startsWith('> ')) {
                if (listItems.length > 0) {
                    renderListItems(listItems, listType)
                    listItems = []
                }
                contentModel.append({
                    "type": "blockquote",
                    "text": line.substring(2)
                })
            } else if (line.startsWith('### ')) {
                if (listItems.length > 0) {
                    renderListItems(listItems, listType)
                    listItems = []
                }
                contentModel.append({
                    "type": "heading",
                    "text": line.substring(4),
                    "level": 3
                })
            } else if (line.startsWith('## ')) {
                if (listItems.length > 0) {
                    renderListItems(listItems, listType)
                    listItems = []
                }
                contentModel.append({
                    "type": "heading",
                    "text": line.substring(3),
                    "level": 2
                })
            } else if (line.startsWith('# ')) {
                if (listItems.length > 0) {
                    renderListItems(listItems, listType)
                    listItems = []
                }
                contentModel.append({
                    "type": "heading",
                    "text": line.substring(2),
                    "level": 1
                })
            } else if (line.startsWith('=>')) {
                if (listItems.length > 0) {
                    renderListItems(listItems, listType)
                    listItems = []
                }
                var linkParts = line.substring(2).trim().split(/\s+/)
                var linkUrl = linkParts[0]
                var linkText = linkParts.slice(1).join(' ') || linkUrl
                contentModel.append({
                    "type": "link",
                    "text": linkText,
                    "url": linkUrl
                })
            } else if (line.trim() !== '') {
                if (listItems.length > 0) {
                    renderListItems(listItems, listType)
                    listItems = []
                }
                contentModel.append({
                    "type": "text",
                    "text": line
                })
            } else {
                if (listItems.length > 0) {
                    renderListItems(listItems, listType)
                    listItems = []
                }
                contentModel.append({
                    "type": "text",
                    "text": ""
                })
            }
        }

        // Render any remaining list items
        if (listItems.length > 0) {
            renderListItems(listItems, listType)
        }
    }

    // Helper function to render list items
    function renderListItems(listItems, listType) {
        contentModel.append({
            "type": "list",
            "items": JSON.stringify(listItems),
            "listType": listType
        })
    }

    // Plain text (text/plain, gopher type 0): one text element per line,
    // never interpreted as gemtext headings/links/lists.
    function parsePlainTextContent(text) {
        clearContent()
        if (!text) {
            return
        }
        var lines = text.split('\n')
        for (var i = 0; i < lines.length; i++) {
            contentModel.append({
                "type": "text",
                "text": lines[i]
            })
        }
    }

    function refreshContent() {
        try {
            if (plainText) {
                parsePlainTextContent(content)
            } else {
                parseAndDisplayGeminiContent(content)
            }
        } catch (e) {
            console.warn("irilon: content parse error: " + e)
        }
    }

    // Parse content when it changes
    onContentChanged: refreshContent()
    onPlainTextChanged: refreshContent()
}
