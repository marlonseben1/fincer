-- +goose Up
-- Revisão das categorias: Assinaturas troca o 📱 pelo 📺, a antiga Compras (👕) vira Vestuário e
-- entram categorias novas, com Compras agora no 🛍️. Lançamentos já categorizados não mudam.
-- Os emojis são o nome principal que o Slack manda no evento de reação (🐾 chega como feet).
UPDATE categorias SET emoji = 'tv', atualizado_em = strftime('%Y-%m-%dT%H:%M:%S', 'now') || '.000000000Z'
WHERE emoji = 'iphone';
UPDATE categorias SET nome = 'Vestuário', atualizado_em = strftime('%Y-%m-%dT%H:%M:%S', 'now') || '.000000000Z'
WHERE emoji = 'shirt';

INSERT INTO categorias (nome, tipo, emoji, criado_em, atualizado_em)
SELECT v.column1, v.column2, v.column3, a.agora, a.agora
FROM (VALUES
    ('Mecânico',          'despesa', 'wrench'),
    ('Contas da casa',    'despesa', 'zap'),
    ('Academia',          'despesa', 'weight_lifter'),
    ('Viagem',            'despesa', 'airplane'),
    ('Compras',           'despesa', 'shopping_bags'),
    ('Seguros',           'despesa', 'shield'),
    ('Pets',              'despesa', 'feet'),
    ('Cuidados pessoais', 'despesa', 'barber'),
    ('Presentes',         'despesa', 'gift'),
    ('Trabalho extra',    'receita', 'briefcase'),
    ('Rendimentos',       'receita', 'chart_with_upwards_trend')
) AS v, (SELECT strftime('%Y-%m-%dT%H:%M:%S', 'now') || '.000000000Z' AS agora) AS a;

-- +goose Down
-- Lançamentos nas categorias novas voltam a ficar sem categoria (favorecidos já usam ON DELETE SET NULL).
UPDATE lancamentos SET categoria_id = NULL
WHERE categoria_id IN (SELECT id FROM categorias WHERE emoji IN ('wrench', 'zap', 'weight_lifter', 'airplane',
    'shopping_bags', 'shield', 'feet', 'barber', 'gift', 'briefcase', 'chart_with_upwards_trend'));
DELETE FROM categorias WHERE emoji IN ('wrench', 'zap', 'weight_lifter', 'airplane', 'shopping_bags', 'shield',
    'feet', 'barber', 'gift', 'briefcase', 'chart_with_upwards_trend');
UPDATE categorias SET nome = 'Compras' WHERE emoji = 'shirt';
UPDATE categorias SET emoji = 'iphone' WHERE emoji = 'tv';
