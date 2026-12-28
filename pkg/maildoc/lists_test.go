package maildoc

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFromHTMLKeepsHandWrittenListsTogether(t *testing.T) {
	t.Parallel()
	// Paragraph margins around "— item" lines: the gap above the list and
	// below it stays, the gaps between its items go.
	doc := FromHTML(`<p>Возьмите с собой:</p><p>— палатку</p><p>— спальник и тёплый коврик</p>
<p>— запас питьевой воды</p><p>Подробнее на сайте.</p>`)
	assert.Equal(t, []bool{false, true, false, false, true}, spaced(doc))

	// A bullet and a no-break space, as builders write it.
	assert.Equal(t, []bool{false, false, false}, spaced(FromHTML(
		`<p>•&nbsp;Длина маршрута — 12 км</p><p>•&nbsp;Привал каждые два часа</p><p>• Ночёвка у озера</p>`)))
	assert.Equal(t, []bool{false, false}, spaced(FromHTML(`<p>1. Регистрация</p><p>2) Отбор</p>`)), "numbers are one kind")
	assert.Equal(t, []bool{false, false}, spaced(FromHTML(`<p>✅ Призы</p><p>📌 Сроки</p>`)), "emoji are one kind")
}

func TestFromHTMLKeepsGapsThatAreNotBetweenItems(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []bool{false, true}, spaced(FromHTML(`<p>• пункт</p><p>— Иван</p>`)), "a different marker is not the same list")
	assert.Equal(t, []bool{false, true}, spaced(FromHTML(`<p>-5 градусов</p><p>-3 завтра</p>`)), "a minus sign is not a bullet")
	assert.Equal(t, []bool{false, true}, spaced(FromHTML(`<p>Итоги:</p><p>Всё хорошо</p>`)))
}

func TestFromHTMLJoinsAListSplitIntoOneListPerItem(t *testing.T) {
	t.Parallel()
	doc := FromHTML(`<h3>Подробности маршрута</h3><ul><li>Длина маршрута</li></ul><ul><li>Привал у реки</li></ul>
<ul><li>Ночёвка у озера</li></ul><p>Ждём вас!</p>`)
	assert.Equal(t, []bool{false, true, false, false, true}, spaced(doc))
	assert.Equal(t, []bool{false, true}, spaced(FromHTML(`<ul><li>a</li></ul><ol><li>b</li></ol>`)), "bullets and numbers are two lists")
}

func TestFromHTMLDropsBlankLinesBetweenItemsInAParagraph(t *testing.T) {
	t.Parallel()
	doc := FromHTML(`<p>Программа:<br><br>• лекции<br><br>• практика<br><br>Начало в 10:00</p>`)
	require.Len(t, doc.Blocks, 1)
	assert.Equal(t, []string{"Программа:", "", "• лекции", "• практика", "", "Начало в 10:00"}, paragraphLines(doc.Blocks[0]))
}

func TestFromTextKeepsListsTogether(t *testing.T) {
	t.Parallel()
	doc := FromText("Возьмите с собой:\n\n— палатку\n\n— спальник\n\n\nПодробнее на сайте.\n")
	require.Len(t, doc.Blocks, 1)
	assert.Equal(
		t,
		[]string{"Возьмите с собой:", "", "— палатку", "— спальник", "", "", "Подробнее на сайте."},
		paragraphLines(doc.Blocks[0]),
	)

	wrapped := FromText("- a long item that\n  wraps onto a second line\n\n- the next item")
	assert.Equal(t, []string{"- a long item that", "  wraps onto a second line", "- the next item"}, paragraphLines(wrapped.Blocks[0]),
		"a wrapped item still ends where the next one starts")

	quoted := FromText("> * one\n>\n> * two")
	require.Len(t, quoted.Blocks, 1)
	require.Len(t, quoted.Blocks[0].Children, 1)
	assert.Equal(t, []string{"* one", "* two"}, paragraphLines(quoted.Blocks[0].Children[0]), "quotes are tightened too")
}

func paragraphLines(block Block) []string {
	var lines []string
	for _, line := range splitLines(block.Inlines) {
		lines = append(lines, lineText(line))
	}
	return lines
}
