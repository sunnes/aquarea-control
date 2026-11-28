-- +goose Up
CREATE TABLE prices (
    area    TEXT NOT NULL,
    ts      TIMESTAMPTZ NOT NULL,
    eur_mwh DOUBLE PRECISION NOT NULL,
    PRIMARY KEY (area, ts)
);

-- +goose Down
DROP TABLE prices;
