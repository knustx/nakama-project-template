const fs = require('fs');
const path = require('path');

const projectRoot = path.resolve(__dirname, '..');
const configPath = path.join(projectRoot, 'tsconfig.json');
const config = JSON.parse(fs.readFileSync(configPath, 'utf8'));
const outputDirectory = path.resolve(projectRoot, config.compilerOptions.outDir);
const javascriptFiles = config.files.map((sourceFile) => {
    const relativePath = path.relative(projectRoot, path.resolve(projectRoot, sourceFile));
    return path.join(outputDirectory, relativePath.replace(/\.ts$/, '.js'));
});
const bundledJavaScript = javascriptFiles
    .map((file) => fs.readFileSync(file, 'utf8'))
    .join('\n');
const outputPath = path.join(projectRoot, 'build', 'index.js');

fs.mkdirSync(path.dirname(outputPath), { recursive: true });
fs.writeFileSync(outputPath, bundledJavaScript);
